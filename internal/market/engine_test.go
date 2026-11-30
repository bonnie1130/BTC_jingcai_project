package market

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"btcupdown/internal/config"
	"btcupdown/internal/models"
	"btcupdown/internal/price"
	"btcupdown/internal/store"
)

// ---- 测试替身 ----

type fakeFeed struct{ p float64 }

func (f *fakeFeed) Name() string                                              { return "fake" }
func (f *fakeFeed) Price(ctx context.Context, symbol string) (float64, error) { return f.p, nil }
func (f *fakeFeed) Klines(ctx context.Context, symbol, interval string, limit int, endTimeMs int64) ([]price.Kline, error) {
	return nil, nil
}

type fakeNotifier struct {
	opened   int
	settled  int
	lastOpen *models.Market
}

func (n *fakeNotifier) NotifyMarketOpened(chatID int64, m *models.Market) {
	n.opened++
	n.lastOpen = m
}

func (n *fakeNotifier) NotifyMarketSettled(chatID int64, m *models.Market, winners []models.Bet, totalPool, fee int64) {
	n.settled++
}

func newTestEngine(t *testing.T) (*Engine, *fakeNotifier) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	auto := true
	cfg := &config.Config{
		Market: config.MarketCfg{
			MinBet:                 10,
			MaxBet:                 10000,
			SettleCheckIntervalSec: 1,
			PriceMin:               0.05,
			PriceMax:               0.95,
			AutoIntervalSec:        300,
			AutoOpen:               &auto,
			FeePercent:             3,
		},
	}
	n := &fakeNotifier{}
	e := NewEngine(cfg, st, &fakeFeed{p: 100}, n)
	t.Cleanup(func() { _ = st.Close() })
	return e, n
}

// 自动开盘：启用群在每个边界自动开盘，且开盘/收盘时间对齐边界。
func TestAutoOpenAligned(t *testing.T) {
	e, n := newTestEngine(t)
	ctx := context.Background()
	if err := e.store.SetAutoEnabled(ctx, -100, true); err != nil {
		t.Fatal(err)
	}
	e.autoOpen(ctx)

	if n.opened != 1 {
		t.Fatalf("应开盘 1 次，实际 %d", n.opened)
	}
	m := n.lastOpen
	interval := 300 * time.Second
	if d := m.CloseAt.Sub(m.OpenAt); d != interval {
		t.Fatalf("时长应为 %v，实际 %v", interval, d)
	}
	if m.OpenAt.Unix()%300 != 0 {
		t.Fatalf("开盘时间未对齐 5 分钟边界: %v", m.OpenAt)
	}
}

// 无缝衔接：上期刚到点还没被结算循环处理时，autoOpen 会先结算旧期再开新期。
func TestAutoOpenSettlesPrevious(t *testing.T) {
	e, n := newTestEngine(t)
	ctx := context.Background()
	if err := e.store.SetAutoEnabled(ctx, -100, true); err != nil {
		t.Fatal(err)
	}

	// 手动开一期已到期的市场（模拟上期刚结束、结算循环还没跑到）
	old, err := e.Open(ctx, -100, 1, 1) // 1 秒后到期
	if err != nil {
		t.Fatal(err)
	}
	old.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", old.ID).
		Update("close_at", old.CloseAt).Error; err != nil {
		t.Fatal(err)
	}

	e.autoOpen(ctx) // 应触发：结算旧期 + 开新期

	if n.settled != 1 {
		t.Fatalf("旧期应被结算 1 次，实际 %d", n.settled)
	}
	if n.opened != 2 { // 1 次手动 + 1 次自动
		t.Fatalf("应累计开盘 2 次，实际 %d", n.opened)
	}
	if m, err := e.Market(ctx, -100); err != nil || m.ID == old.ID {
		t.Fatalf("应存在新的 open 市场，got %v err %v", m, err)
	}
}

// 有更长的手动市场在跑时，自动开盘跳过该群（不报错、不开新期）。
func TestAutoOpenSkipsLongMarket(t *testing.T) {
	e, n := newTestEngine(t)
	ctx := context.Background()
	if err := e.store.SetAutoEnabled(ctx, -100, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Open(ctx, -100, 1, 3600); err != nil { // 1 小时手动市场
		t.Fatal(err)
	}
	e.autoOpen(ctx)
	if n.opened != 1 || n.settled != 0 {
		t.Fatalf("不应影响进行中的长市场: opened=%d settled=%d", n.opened, n.settled)
	}
}

// 底仓机制：开盘 UP/DOWN 各 500，价格 1:1；下注后价格平滑变动；结算赔付正确。
func TestSeededMarket(t *testing.T) {
	e, n := newTestEngine(t)
	e.cfg.Market.SeedAmount = 500
	ctx := context.Background()

	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalUp != 500 || m.TotalDown != 500 || m.Seed != 500 {
		t.Fatalf("底仓未注入: up=%d down=%d seed=%d", m.TotalUp, m.TotalDown, m.Seed)
	}
	up, down := e.SidePrices(context.Background(), m)
	if up != 0.5 || down != 0.5 {
		t.Fatalf("开盘价应为 0.5/0.5，实际 %.2f/%.2f", up, down)
	}

	// 用户押 UP 100 @0.5 → 200 份
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42, DisplayName: "t"}, 1000); err != nil {
		t.Fatal(err)
	}
	bet, m2, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100)
	if err != nil {
		t.Fatal(err)
	}
	if bet.Price != 0.5 || bet.Shares != 200 {
		t.Fatalf("应为 0.5 买 200 份，实际 %.2f 买 %.1f 份", bet.Price, bet.Shares)
	}
	// 下注后 DOWN 价格应平滑变动：500/1100 ≈ 0.4545（无底仓时会是极值 0.05）
	_, downAfter := e.SidePrices(context.Background(), m2)
	if downAfter < 0.4 || downAfter > 0.5 {
		t.Fatalf("DOWN 价格应平滑落在 0.40~0.50，实际 %.3f", downAfter)
	}

	// 到期结算（feed 固定 100 = 开盘价，不涨不跌 → down 赢；
	// 唯一注单押 up 输 → 无人押中 → 退注金扣 3% 手续费：100-3=97
	m2.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m2.ID).
		Update("close_at", m2.CloseAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	if n.settled != 1 {
		t.Fatalf("应结算 1 次，实际 %d", n.settled)
	}
	u, err := e.store.GetUser(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	// 1000 - 100 注金：无人押中 → 注金滚存，不再退款
	if u.Balance != 900 {
		t.Fatalf("注金滚存后余额应为 900，实际 %d", u.Balance)
	}
}

// 手续费模型：平台抽流水 3%，赢家按锁定份数瓜分扣费后的奖池；
// 总赔付恒等于奖池-手续费，平台零垫付。
func TestFeeModel(t *testing.T) {
	e, n := newTestEngine(t)
	ctx := context.Background()

	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	// 双方各押 100（空池开局价 0.5，各得 200 份）
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42, DisplayName: "A"}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 43, DisplayName: "B"}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 43, models.BetSideDown, 100); err != nil {
		t.Fatal(err)
	}

	// 到期结算：收盘 > 开盘 → up 赢。为制造 up 赢，把开盘价改低
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m.ID).
		Update("open_price", 90.0).Error; err != nil {
		t.Fatal(err)
	}
	m.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m.ID).
		Update("close_at", m.CloseAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	if n.settled != 1 {
		t.Fatalf("应结算 1 次，实际 %d", n.settled)
	}

	// 奖池 200，手续费 3% = 6，可分配 194
	// A（up）200 份独享 → 得 194；B（down）输光
	uA, err := e.store.GetUser(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	if uA.Balance != 1094 { // 1000 - 100 + 194
		t.Fatalf("赢家余额应为 1094，实际 %d", uA.Balance)
	}
	uB, err := e.store.GetUser(ctx, 43)
	if err != nil {
		t.Fatal(err)
	}
	if uB.Balance != 900 { // 1000 - 100
		t.Fatalf("输家余额应为 900，实际 %d", uB.Balance)
	}
}

// 滚存链路：无人押中 → 奖池滚存 → 下一期开盘注入 → 下期赢家连本带利瓜分。
func TestCarryOver(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()

	// 第 1 期：A、B 都押涨 100，结果跌 → 无人押中，奖池滚存
	m1, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42, DisplayName: "A"}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	// 开盘价抬高 → 收盘(100) < 开盘 → 跌赢 → 都押涨的全输
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m1.ID).
		Update("open_price", 120.0).Error; err != nil {
		t.Fatal(err)
	}
	m1.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m1.ID).
		Update("close_at", m1.CloseAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	// 滚存 = 100 - 3(手续费) = 97
	// 第 2 期：开盘领取滚存
	m2, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if m2.CarryIn != 97 {
		t.Fatalf("第 2 期应领取滚存 97，实际 %d", m2.CarryIn)
	}
	// A 再押涨 100
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	// 开盘价压低 → 收盘(100) > 开盘 → 涨赢 → A 独享（本期注金 + 滚存 − 手续费）
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m2.ID).
		Update("open_price", 90.0).Error; err != nil {
		t.Fatal(err)
	}
	m2.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m2.ID).
		Update("close_at", m2.CloseAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	// 可分配 = 100(注金) + 97(滚存) - 3(手续费) = 194；A 900 - 100 + 194 = 994
	uA, err := e.store.GetUser(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	if uA.Balance != 994 {
		t.Fatalf("滚存瓜分后 A 余额应为 994，实际 %d", uA.Balance)
	}
}

// 赢家保本：同方向不同价入场的两个赢家，都至少拿回本金；
// 剩余奖金按份数瓜分（低价早鸟多分）；总赔付恒等于可分配池。
func TestWinnerFloor(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()

	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{42, 43, 44} {
		if _, err := e.store.UpsertUser(ctx, &models.User{ID: id, DisplayName: "u"}, 1000); err != nil {
			t.Fatal(err)
		}
	}
	// A 先押涨 100（空池价 0.5 → 200 份）
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	// B 后押涨 100（价格升高 → 份数更少）
	if _, _, err := e.Bet(ctx, -100, 43, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	// C 押跌 100
	if _, _, err := e.Bet(ctx, -100, 44, models.BetSideDown, 100); err != nil {
		t.Fatal(err)
	}

	// 收盘 > 开盘 → 涨赢
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m.ID).
		Update("open_price", 90.0).Error; err != nil {
		t.Fatal(err)
	}
	m.CloseAt = time.Now().Add(-time.Second)
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", m.ID).
		Update("close_at", m.CloseAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}

	// 可分配 = 300 − 9 = 291；赢家 A、B 共押 200 → 保本后剩 91 按份数分
	var bets []models.Bet
	if err := e.store.DB().Where("market_id = ?", m.ID).Find(&bets).Error; err != nil {
		t.Fatal(err)
	}
	var payoutA, payoutB, totalWin int64
	for _, b := range bets {
		t.Logf("bet user=%d side=%s amount=%d price=%.3f shares=%.1f status=%s payout=%d",
			b.UserID, b.Side, b.Amount, b.Price, b.Shares, b.Status, b.Payout)
		if b.Status == models.BetStatusWon {
			totalWin += b.Payout
			if b.UserID == 42 {
				payoutA = b.Payout
			}
			if b.UserID == 43 {
				payoutB = b.Payout
			}
		}
	}
	if payoutA < 100 || payoutB < 100 {
		t.Fatalf("赢家保本失败：A=%d B=%d（应 ≥ 100）", payoutA, payoutB)
	}
	if payoutA <= payoutB {
		t.Fatalf("早鸟应分得更多：A=%d 应 > B=%d", payoutA, payoutB)
	}
	if totalWin != 291 {
		t.Fatalf("总赔付应恒等于可分配池 291，实际 %d", totalWin)
	}
}

// 期号命名：00:00 为第 1 期，每 5 分钟递增，格式 20261023第N期。
func TestPeriodLabel(t *testing.T) {
	cases := []struct {
		h, m, s int
		want    string
	}{
		{0, 0, 0, "20261023第1期"},
		{0, 5, 0, "20261023第2期"},
		{13, 25, 0, "20261023第162期"},
		{23, 55, 0, "20261023第288期"},
	}
	for _, c := range cases {
		openAt := time.Date(2026, 10, 23, c.h, c.m, c.s, 0, time.Local)
		if got := PeriodLabel(openAt, 300); got != c.want {
			t.Errorf("PeriodLabel(%02d:%02d:%02d) = %q, want %q", c.h, c.m, c.s, got, c.want)
		}
	}
}

// 未启用的群不自动开盘。
func TestAutoOpenDisabledChat(t *testing.T) {
	e, n := newTestEngine(t)
	e.autoOpen(context.Background())
	if n.opened != 0 {
		t.Fatalf("无启用群时不应开盘，实际 %d", n.opened)
	}
}
