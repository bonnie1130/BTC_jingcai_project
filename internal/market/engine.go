// Package market 竞猜市场引擎：开盘 → 下注 → 封盘 → 结算 → 赔付。
//
// 资金模型（纯用户资金池 + 平台手续费）：
//
//	奖池     = 本期用户注金 + 上期滚存 + 平台底仓(2×seed，默认 0)
//	手续费   = 本期用户注金 × fee_percent%（滚存已在上期抽过，底仓是平台自己的钱，都不抽）
//	可分配   = 奖池 − 手续费
//	有赢家   → 赢家先拿回本金，可分配剩余部分按"锁定份数"瓜分（份数 = 注金 ÷ 下单时盘口价）
//	无赢家   → 可分配（扣除底仓）全部滚存到本群下一期
//	取价失败 → 流局：全额退款，滚存原样退回
//
// 盘口价只决定"赢家之间怎么分剩余奖金"，不影响输赢本身，平台永不垫付。
package market

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"time"

	"btcupdown/internal/config"
	"btcupdown/internal/models"
	"btcupdown/internal/price"
	"btcupdown/internal/store"
)

// Notifier 引擎向群里推送消息的出口（由 bot 层实现）。
type Notifier interface {
	NotifyMarketOpened(chatID int64, m *models.Market)
	NotifyMarketSettled(chatID int64, m *models.Market, winners []models.Bet, totalPool, fee int64)
}

type Engine struct {
	cfg   *config.Config
	store *store.Store
	feed  price.Feed
	noti  Notifier
}

func NewEngine(cfg *config.Config, st *store.Store, feed price.Feed, noti Notifier) *Engine {
	return &Engine{cfg: cfg, store: st, feed: feed, noti: noti}
}

var (
	ErrMarketActive  = errors.New("本群已有进行中的市场，请等待结算")
	ErrNoOpenMarket  = errors.New("当前没有进行中的市场，先 /open 开一期")
	ErrBetClosed     = errors.New("本期已停止下注，请等下一期")
	ErrBetOutOfRange = errors.New("注额超出限制")
	ErrBadSide       = errors.New("下注方向无效")
)

// Open 在群里开一期新市场（手动）：快照开盘价，写库，通知群。
func (e *Engine) Open(ctx context.Context, chatID, creatorID int64, durationSec int64) (*models.Market, error) {
	if durationSec <= 0 {
		durationSec = e.cfg.Market.DefaultDurationSec
	}
	now := time.Now()
	return e.openMarket(ctx, chatID, creatorID, now, now.Add(time.Duration(durationSec)*time.Second))
}

// openMarket 开盘内核：起止时间精确指定（自动开盘用它对齐整点边界）。
func (e *Engine) openMarket(ctx context.Context, chatID, creatorID int64, openAt, closeAt time.Time) (*models.Market, error) {
	if _, err := e.store.GetOpenMarket(ctx, chatID); err == nil {
		return nil, ErrMarketActive // 快速路径：省一次取价
	}
	if !closeAt.After(openAt) {
		return nil, errors.New("收盘时间必须晚于开盘时间")
	}
	p, err := e.feed.Price(ctx, "BTCUSDT")
	if err != nil {
		return nil, fmt.Errorf("获取开盘价失败: %w", err)
	}
	seed := e.cfg.Market.SeedAmount
	m := &models.Market{
		ChatID:    chatID,
		CreatorID: creatorID,
		Asset:     "BTCUSDT",
		OpenPrice: p,
		OpenAt:    openAt,
		CloseAt:   closeAt,
		Status:    models.MarketStatusOpen,
		Seed:      seed,
		TotalUp:   seed,
		TotalDown: seed,
	}
	// 原子：再次确认无 open 市场 + 领取滚存 + 建市场（失败时滚存不会丢）
	if err := e.store.OpenMarket(ctx, m); err != nil {
		if errors.Is(err, store.ErrMarketExists) {
			return nil, ErrMarketActive
		}
		return nil, err
	}
	if m.CarryIn > 0 {
		log.Printf("[engine] chat %d: carry-over %d injected into market %d", chatID, m.CarryIn, m.ID)
	}
	if e.noti != nil {
		e.noti.NotifyMarketOpened(chatID, m)
	}
	return m, nil
}

// BetDeadline 本期停止下注的时刻（收盘时间 − bet_cutoff_sec）。
func (e *Engine) BetDeadline(m *models.Market) time.Time {
	return m.CloseAt.Add(-time.Duration(e.cfg.Market.BetCutoffSec) * time.Second)
}

// Bet 用户下注：按当前盘口价买入份额（价格当场锁定），扣款入池。
func (e *Engine) Bet(ctx context.Context, chatID, userID int64, side models.BetSide, amount int64) (*models.Bet, *models.Market, error) {
	if !side.Valid() {
		return nil, nil, ErrBadSide
	}
	m, err := e.store.GetOpenMarket(ctx, chatID)
	if err != nil {
		return nil, nil, ErrNoOpenMarket
	}
	if amount < e.cfg.Market.MinBet || amount > e.cfg.Market.MaxBet {
		return nil, nil, fmt.Errorf("%w (min=%d, max=%d)", ErrBetOutOfRange, e.cfg.Market.MinBet, e.cfg.Market.MaxBet)
	}
	now := time.Now()
	if !now.Before(e.BetDeadline(m)) {
		return nil, m, ErrBetClosed
	}
	p := e.SidePrice(ctx, m, side)
	bet := &models.Bet{
		MarketID: m.ID,
		UserID:   userID,
		Side:     side,
		Amount:   amount,
		Price:    p,
		Shares:   float64(amount) / p,
		Status:   models.BetStatusActive,
	}
	// 事务内再次校验：市场仍 open 且 close_at > now + cutoff（防止与封盘竞争）
	lockAt := now.Add(time.Duration(e.cfg.Market.BetCutoffSec) * time.Second)
	if err := e.store.PlaceBet(ctx, bet, lockAt); err != nil {
		switch {
		case errors.Is(err, store.ErrInsufficientBalance):
			return nil, m, store.ErrInsufficientBalance
		case errors.Is(err, store.ErrMarketClosed):
			return nil, m, ErrBetClosed
		}
		return nil, m, err
	}
	return bet, m, nil
}

// PeriodParts 期号的组成部分：日期（YYYYMMDD）与当天第几期（00:00 为 1）。
func PeriodParts(openAt time.Time, intervalSec int) (string, int) {
	if intervalSec <= 0 {
		intervalSec = 300
	}
	secs := openAt.Hour()*3600 + openAt.Minute()*60 + openAt.Second()
	return openAt.Format("20060102"), secs/intervalSec + 1
}

// PeriodLabel 期号命名（中文格式）：按开盘时间计算当天第几期，如 "20261023第162期"。
func PeriodLabel(openAt time.Time, intervalSec int) string {
	date, no := PeriodParts(openAt, intervalSec)
	return fmt.Sprintf("%s第%d期", date, no)
}

// PriceBreakdown 盘口价的组成（后台/调试展示用）。
type PriceBreakdown struct {
	Money   float64 // 资金信号：UP 注金占比（空池 0.5）
	Signal  float64 // 行情信号：sigmoid(scale × 涨跌幅)
	Weight  float64 // 资金信号权重 w
	Raw     float64 // 融合值 w×Money + (1−w)×Signal（未截断）
	Up      float64 // 截断后的 UP 价
	Down    float64 // 截断后的 DOWN 价
	Current float64 // 计算时的 BTC 现价（取价失败为 0）
}

// Breakdown 计算盘口价及其组成：
//
//	p_up = clamp( w × 资金占比 + (1−w) × 行情信号 , price_min, price_max )
//	p_down = clamp( 1 − p_up , price_min, price_max )
//
//	资金占比 = UP 注金 / (UP + DOWN 注金)，空池时 0.5
//	行情信号 = 1 / (1 + e^(−scale × (现价−开盘价)/开盘价))，取价失败时 0.5
func (e *Engine) Breakdown(ctx context.Context, m *models.Market) PriceBreakdown {
	w := e.cfg.Market.PoolWeight
	if w <= 0 || w > 1 {
		w = 0.5
	}
	scale := e.cfg.Market.PriceSignalScale
	if scale <= 0 {
		scale = 600
	}
	b := PriceBreakdown{Money: 0.5, Signal: 0.5, Weight: w}
	if total := m.TotalUp + m.TotalDown; total > 0 {
		b.Money = float64(m.TotalUp) / float64(total)
	}
	if cur, err := e.feed.Price(ctx, m.Asset); err == nil && m.OpenPrice > 0 {
		b.Current = cur
		d := (cur - m.OpenPrice) / m.OpenPrice
		b.Signal = 1.0 / (1.0 + math.Exp(-scale*d))
	}
	b.Raw = w*b.Money + (1-w)*b.Signal
	b.Up = clampPrice(b.Raw, e.cfg.Market.PriceMin, e.cfg.Market.PriceMax)
	b.Down = clampPrice(1-b.Up, e.cfg.Market.PriceMin, e.cfg.Market.PriceMax)
	return b
}

// SidePrices 双方向当前盘口价（用于展示）。
func (e *Engine) SidePrices(ctx context.Context, m *models.Market) (up, down float64) {
	b := e.Breakdown(ctx, m)
	return b.Up, b.Down
}

// SidePrice 某一方向的当前盘口价。
func (e *Engine) SidePrice(ctx context.Context, m *models.Market, side models.BetSide) float64 {
	up, down := e.SidePrices(ctx, m)
	if side == models.BetSideDown {
		return down
	}
	return up
}

// Quote 某方向下注 amount 的报价：成交价、可得份数、若此刻结算的预计回报（含本金）。
type Quote struct {
	Side     models.BetSide
	Price    float64
	Shares   float64
	Payout   int64   // 若此刻结算且该方向赢，预计总回报（含本金）
	Multiple float64 // Payout / amount
}

// Board 盘口看板：价格拆解 + 两个方向的报价（只取一次 BTC 价格、查一次份数）。
type Board struct {
	Breakdown PriceBreakdown
	Up, Down  Quote
}

// Board 计算两个方向各下注 amount 的报价。
func (e *Engine) Board(ctx context.Context, m *models.Market, amount int64) Board {
	bd := e.Breakdown(ctx, m)
	upShares, downShares, err := e.store.SideShares(ctx, m.ID)
	if err != nil {
		log.Printf("[engine] side shares market %d: %v", m.ID, err)
	}
	return Board{
		Breakdown: bd,
		Up:        e.quote(m, models.BetSideUp, amount, bd.Up, upShares),
		Down:      e.quote(m, models.BetSideDown, amount, bd.Down, downShares),
	}
}

// quote 按结算公式估算：假设本单成交后立即结算、且该方向赢。
//
//	可分配 = 总池(含本单) + 滚存 − 手续费(含本单)
//	回报   = 本金 + (可分配 − 赢方总注金) × 本单份数 / 赢方总份数
func (e *Engine) quote(m *models.Market, side models.BetSide, amount int64, price, sideShares float64) Quote {
	q := Quote{Side: side, Price: price}
	if amount <= 0 || price <= 0 {
		return q
	}
	q.Shares = float64(amount) / price
	real := m.RealStaked() + amount
	fee := real * e.cfg.Market.FeePercent / 100
	dist := m.TotalUp + m.TotalDown + amount + m.CarryIn - fee
	sideStake := m.TotalDown - m.Seed + amount
	if side == models.BetSideUp {
		sideStake = m.TotalUp - m.Seed + amount
	}
	if dist >= sideStake {
		q.Payout = amount + int64(math.Floor(float64(dist-sideStake)*q.Shares/(sideShares+q.Shares)))
	} else {
		q.Payout = dist * amount / sideStake
	}
	q.Multiple = float64(q.Payout) / float64(amount)
	return q
}

func clampPrice(p, min, max float64) float64 {
	if p < min {
		return min
	}
	if p > max {
		return max
	}
	return p
}

// Market 当前市场（用于 /market 展示）。
func (e *Engine) Market(ctx context.Context, chatID int64) (*models.Market, error) {
	m, err := e.store.GetOpenMarket(ctx, chatID)
	if err != nil {
		return nil, ErrNoOpenMarket
	}
	return m, nil
}

// Run 结算循环：每 tick 检查到期市场 → 封盘 → 取收盘价 → 结算 → 通知。
func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(e.cfg.Market.SettleCheckIntervalSec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.settleDue(ctx); err != nil {
				log.Printf("[engine] settle error: %v", err)
			}
		}
	}
}

func (e *Engine) settleDue(ctx context.Context) error {
	// close_at 在 SQLite 中以时间文本存储，查询参数必须传 time.Time。
	ms, err := e.store.MarketsToSettle(ctx, time.Now())
	if err != nil {
		return err
	}
	for i := range ms {
		if err := e.settleOne(ctx, &ms[i]); err != nil && !errors.Is(err, store.ErrAlreadySettled) {
			log.Printf("[engine] settle market %d: %v", ms[i].ID, err)
		}
	}
	return nil
}

// RunAuto 自动开盘循环：在整点边界（如每 5 分钟：00:00、00:05…）给开启自动开盘的群开盘。
func (e *Engine) RunAuto(ctx context.Context) {
	if !e.cfg.AutoOpenEnabled() {
		log.Printf("[engine] 自动开盘总开关关闭，跳过")
		return
	}
	interval := time.Duration(e.cfg.Market.AutoIntervalSec) * time.Second
	log.Printf("[engine] 自动开盘启动：每 %s 一期（整点边界对齐）", interval)
	for {
		now := time.Now()
		next := now.Truncate(interval).Add(interval)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
			e.autoOpen(ctx)
		}
	}
}

// autoOpen 在边界时刻给每个启用群开盘；若上期刚到点还没结算，先触发结算再重试。
func (e *Engine) autoOpen(ctx context.Context) {
	chats, err := e.store.AutoChats(ctx)
	if err != nil {
		log.Printf("[engine] auto chats: %v", err)
		return
	}
	if len(chats) == 0 {
		return
	}
	interval := time.Duration(e.cfg.Market.AutoIntervalSec) * time.Second
	boundary := time.Now().Truncate(interval)
	// 上期刚到点、结算循环可能还没跑到：开盘前先统一结算一次到期市场
	// （结算靠两道 CAS 保证幂等，与 Run 循环并发也不会重复入账/重复滚存）
	if serr := e.settleDue(ctx); serr != nil {
		log.Printf("[engine] settle before auto open: %v", serr)
	}
	for _, chatID := range chats {
		_, err := e.openMarket(ctx, chatID, 0, boundary, boundary.Add(interval)) // creator=0 表示系统开盘
		if err != nil {
			if errors.Is(err, ErrMarketActive) {
				continue // 该群有更长的手动市场在跑，跳过本期
			}
			log.Printf("[engine] auto open chat %d: %v", chatID, err)
		}
	}
}

// closePrice 收盘价：优先取收盘时刻那根 1 秒 K 线的收盘价（结算轮询有几秒延迟，
// 用实时价会让结果取决于结算何时跑到）；K 线不可用时退回实时价，重试 3 次。
func (e *Engine) closePrice(ctx context.Context, m *models.Market) (float64, error) {
	closeMs := m.CloseAt.UnixMilli()
	if ks, err := e.feed.Klines(ctx, m.Asset, "1s", 1, closeMs-1); err == nil && len(ks) > 0 {
		k := ks[len(ks)-1]
		if k.OpenTime <= closeMs && closeMs-k.OpenTime <= 5000 && k.Close > 0 {
			return k.Close, nil
		}
	}
	var (
		p   float64
		err error
	)
	for i := 0; i < 3; i++ {
		if p, err = e.feed.Price(ctx, m.Asset); err == nil {
			return p, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return 0, err
}

func (e *Engine) settleOne(ctx context.Context, m *models.Market) error {
	// 1. 封盘（CAS）。open → closed 失败说明别的协程已经接手，直接退出，避免重复结算。
	//    status 已是 closed 的（上次结算中途失败）直接重试；落库时还有一道 CAS 兜底。
	if m.Status == models.MarketStatusOpen {
		ok, err := e.store.CloseMarket(ctx, m.ID)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		m.Status = models.MarketStatusClosed
	}

	// 2. 收盘价
	closePrice, err := e.closePrice(ctx, m)
	if err != nil {
		return e.cancelMarket(ctx, m, fmt.Sprintf("喂价失败: %v", err))
	}
	m.ClosePrice = closePrice
	m.Outcome = models.OutcomeDown // 平盘算跌
	if closePrice > m.OpenPrice {
		m.Outcome = models.OutcomeUp
	}
	now := time.Now()
	m.SettledAt = &now

	bets, err := e.store.MarketBets(ctx, m.ID)
	if err != nil {
		return err
	}

	// 3. 计算赔付
	totalPool := m.TotalUp + m.TotalDown // 含底仓
	realStaked := m.RealStaked()
	fee := realStaked * e.cfg.Market.FeePercent / 100
	distributable := totalPool + m.CarryIn - fee

	winners := make([]models.Bet, 0, len(bets))
	var winStake int64
	var winShares float64
	for _, b := range bets {
		if b.Status == models.BetStatusActive && isWinner(b, m.Outcome) {
			winners = append(winners, b)
			winStake += b.Amount
			winShares += betShares(b)
		}
	}

	var carryOut int64
	switch {
	case len(winners) == 0:
		// 无人押中：用户注金 + 滚存 − 手续费 全部滚到下一期；底仓退回平台（不计入滚存）
		carryOut = realStaked + m.CarryIn - fee
		if carryOut < 0 {
			carryOut = 0
		}
	case distributable >= winStake && winShares > 0:
		// 赢家保本 + 剩余按份数瓜分；最后一位赢家吃掉取整余数，保证总赔付 == 可分配
		surplus := distributable - winStake
		var paid int64
		for i := range winners {
			w := &winners[i]
			w.Payout = w.Amount + int64(math.Floor(float64(surplus)*betShares(*w)/winShares))
			paid += w.Payout
		}
		winners[len(winners)-1].Payout += distributable - paid
	default:
		// 极端情况：赢家注金合计 > 可分配（手续费吃光利润）或全是旧注单 → 按注金比例分可分配池
		var paid int64
		for i := range winners {
			w := &winners[i]
			w.Payout = distributable * w.Amount / winStake
			paid += w.Payout
		}
		winners[len(winners)-1].Payout += distributable - paid
	}

	payoutByID := make(map[uint]int64, len(winners))
	for i := range winners {
		winners[i].Status = models.BetStatusWon
		payoutByID[winners[i].ID] = winners[i].Payout
	}
	for i := range bets {
		b := &bets[i]
		if b.Status != models.BetStatusActive {
			continue
		}
		if p, ok := payoutByID[b.ID]; ok {
			b.Status, b.Payout = models.BetStatusWon, p
		} else {
			b.Status, b.Payout = models.BetStatusLost, 0
		}
	}
	m.Fee, m.CarryOut = fee, carryOut

	// 4. 落库 + 入账 + 滚存（同一事务）
	if err := e.store.SettleMarket(ctx, m, bets); err != nil {
		return err
	}
	m.Status = models.MarketStatusSettled

	// 5. 通知群
	if e.noti != nil {
		e.noti.NotifyMarketSettled(m.ChatID, m, winners, totalPool, fee)
	}
	var winnerPayout int64
	for _, w := range winners {
		winnerPayout += w.Payout
	}
	log.Printf("[engine] market %d settled: outcome=%s staked=%d carryIn=%d fee=%d payouts=%d carryOut=%d",
		m.ID, m.Outcome, realStaked, m.CarryIn, fee, winnerPayout, carryOut)
	return nil
}

// cancelMarket 流局：全额退款，滚存原样退回该群，不抽手续费。
func (e *Engine) cancelMarket(ctx context.Context, m *models.Market, reason string) error {
	m.Outcome = models.OutcomeNone
	now := time.Now()
	m.SettledAt = &now
	m.Fee = 0
	m.CarryOut = m.CarryIn
	bets, err := e.store.MarketBets(ctx, m.ID)
	if err != nil {
		return err
	}
	for i := range bets {
		if bets[i].Status == models.BetStatusActive {
			bets[i].Status = models.BetStatusRefund
			bets[i].Payout = bets[i].Amount
		}
	}
	if err := e.store.SettleMarket(ctx, m, bets); err != nil {
		return err
	}
	m.Status = models.MarketStatusSettled
	if e.noti != nil {
		e.noti.NotifyMarketSettled(m.ChatID, m, nil, m.TotalUp+m.TotalDown, 0)
	}
	log.Printf("[engine] market %d canceled: %s", m.ID, reason)
	return nil
}

// betShares 注单份数；旧注单没有锁定价时按 0.5 的价格折算。
func betShares(b models.Bet) float64 {
	if b.Shares > 0 {
		return b.Shares
	}
	return float64(b.Amount) / 0.5
}

func isWinner(b models.Bet, o models.Outcome) bool {
	return (b.Side == models.BetSideUp && o == models.OutcomeUp) ||
		(b.Side == models.BetSideDown && o == models.OutcomeDown)
}
