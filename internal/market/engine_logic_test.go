package market

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"btcupdown/internal/models"
	"btcupdown/internal/store"
)

// expire 把市场收盘时间改到过去，并可改开盘价以控制结果。
func expire(t *testing.T, e *Engine, id uint, openPrice float64) {
	t.Helper()
	if err := e.store.DB().Model(&models.Market{}).Where("id = ?", id).
		Updates(map[string]any{"close_at": time.Now().Add(-time.Second), "open_price": openPrice}).Error; err != nil {
		t.Fatal(err)
	}
}

func carryOf(t *testing.T, e *Engine, chatID int64) int64 {
	t.Helper()
	cs, err := e.store.GetChatSetting(context.Background(), chatID)
	if err != nil {
		return 0
	}
	return cs.CarryOver
}

// 并发结算同一个市场：只结算一次，滚存不重复累加。
func TestConcurrentSettleNoDoubleCarry(t *testing.T) {
	e, n := newTestEngine(t)
	ctx := context.Background()
	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	expire(t, e, m.ID, 120) // 收盘 100 < 开盘 120 → 跌赢 → 无人押中

	// 两个协程拿到同一份"待结算"快照后同时结算
	ms, err := e.store.MarketsToSettle(ctx, time.Now())
	if err != nil || len(ms) != 1 {
		t.Fatalf("待结算市场应为 1，实际 %d err %v", len(ms), err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		mm := ms[0]
		wg.Add(1)
		go func() { defer wg.Done(); _ = e.settleOne(ctx, &mm) }()
	}
	wg.Wait()

	if n.settled != 1 {
		t.Fatalf("应只结算 1 次，实际 %d", n.settled)
	}
	if c := carryOf(t, e, -100); c != 97 {
		t.Fatalf("滚存应为 97（100 − 3 手续费），实际 %d", c)
	}
}

// 已过收盘时间但还没结算：不能再下注。
func TestBetAfterCloseRejected(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()
	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	expire(t, e, m.ID, 100)
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); !errors.Is(err, ErrBetClosed) {
		t.Fatalf("收盘后下注应返回 ErrBetClosed，实际 %v", err)
	}
	u, _ := e.store.GetUser(ctx, 42)
	if u.Balance != 1000 {
		t.Fatalf("被拒的下注不应扣款，余额 %d", u.Balance)
	}
}

// bet_cutoff_sec：收盘前 N 秒停止下注。
func TestBetCutoff(t *testing.T) {
	e, _ := newTestEngine(t)
	e.cfg.Market.BetCutoffSec = 30
	ctx := context.Background()
	if _, err := e.Open(ctx, -100, 1, 20); err != nil { // 20 秒后收盘，已在停止下注窗口内
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); !errors.Is(err, ErrBetClosed) {
		t.Fatalf("停止下注窗口内应拒绝，实际 %v", err)
	}
}

// 非法方向被拒绝（回调数据可伪造）。
func TestBadSideRejected(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()
	if _, err := e.Open(ctx, -100, 1, 300); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSide("sideways"), 100); !errors.Is(err, ErrBadSide) {
		t.Fatalf("非法方向应返回 ErrBadSide，实际 %v", err)
	}
}

// 有底仓时无人押中：底仓退回平台，不进入滚存；手续费只按用户注金抽。
func TestSeedNotCarried(t *testing.T) {
	e, _ := newTestEngine(t)
	e.cfg.Market.SeedAmount = 500
	ctx := context.Background()
	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	expire(t, e, m.ID, 120)
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	if c := carryOf(t, e, -100); c != 97 {
		t.Fatalf("滚存应只含用户注金 100 − 3 = 97，实际 %d", c)
	}
}

// 赔付取整：总赔付恰好等于可分配池，账务汇总与之一致。
func TestPayoutSumAndTotals(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()
	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2, 3, 4} {
		if _, err := e.store.UpsertUser(ctx, &models.User{ID: id}, 1000); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []struct {
		id   int64
		side models.BetSide
		amt  int64
	}{{1, models.BetSideUp, 33}, {2, models.BetSideUp, 77}, {3, models.BetSideUp, 51}, {4, models.BetSideDown, 199}} {
		if _, _, err := e.Bet(ctx, -100, b.id, b.side, b.amt); err != nil {
			t.Fatal(err)
		}
	}
	expire(t, e, m.ID, 90) // 涨赢
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	bets, _ := e.store.MarketBets(ctx, m.ID)
	var paid int64
	for _, b := range bets {
		paid += b.Payout
	}
	staked := int64(33 + 77 + 51 + 199)
	fee := staked * 3 / 100
	if paid != staked-fee {
		t.Fatalf("总赔付应为 %d，实际 %d", staked-fee, paid)
	}
	tot, err := e.store.Totals(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if tot.PlatformPL != fee || tot.FeeIncome != fee || tot.RealStaked != staked || tot.Payouts != paid {
		t.Fatalf("账务汇总不一致: %+v (fee=%d paid=%d)", tot, fee, paid)
	}
}

// 盘口报价：预计回报与实际结算一致。
func TestBoardQuoteMatchesSettlement(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()
	m, err := e.Open(ctx, -100, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	// 空池：只有自己押，回报 = 本金 − 手续费
	if q := e.Board(ctx, m, 100).Up; q.Price != 0.5 || q.Shares != 200 || q.Payout != 97 {
		t.Fatalf("空池报价应为 0.5 / 200 份 / 回报 97，实际 %+v", q)
	}
	for _, id := range []int64{42, 43} {
		if _, err := e.store.UpsertUser(ctx, &models.User{ID: id}, 1000); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.Bet(ctx, -100, 43, models.BetSideDown, 100); err != nil {
		t.Fatal(err)
	}
	m, _ = e.Market(ctx, -100)
	q := e.Board(ctx, m, 100).Up // 对手已押跌 100：押涨 100 若赢 → 200 − 6 = 194
	if q.Payout != 194 {
		t.Fatalf("预计回报应为 194，实际 %+v", q)
	}
	if _, _, err := e.Bet(ctx, -100, 42, models.BetSideUp, 100); err != nil {
		t.Fatal(err)
	}
	expire(t, e, m.ID, 90) // 涨赢
	if err := e.settleDue(ctx); err != nil {
		t.Fatal(err)
	}
	u, _ := e.store.GetUser(ctx, 42)
	if got := u.Balance - 900; got != q.Payout {
		t.Fatalf("实际回报 %d 应等于报价 %d", got, q.Payout)
	}
}

// 余额调整写流水；余额不足不扣款。
func TestAdjustBalanceLedger(t *testing.T) {
	e, _ := newTestEngine(t)
	ctx := context.Background()
	if _, err := e.store.UpsertUser(ctx, &models.User{ID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AdjustBalance(ctx, 42, -2000, models.TxTypeWithdraw, 7, "x"); !errors.Is(err, store.ErrInsufficientBalance) {
		t.Fatalf("应余额不足，实际 %v", err)
	}
	u, err := e.store.AdjustBalance(ctx, 42, 500, models.TxTypeDeposit, 7, "充值")
	if err != nil || u.Balance != 1500 {
		t.Fatalf("充值后余额应为 1500，实际 %v err %v", u, err)
	}
	txs, err := e.store.Transactions(ctx, 42, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(txs) != 2 || txs[0].Type != models.TxTypeDeposit || txs[0].BalanceAfter != 1500 || txs[1].Type != models.TxTypeSignupBonus {
		t.Fatalf("流水不正确: %+v", txs)
	}
}
