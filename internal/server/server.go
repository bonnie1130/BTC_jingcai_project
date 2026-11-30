// Package server Gin HTTP 层：健康检查、Telegram webhook（仅 webhook 模式）、管理后台。
package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"btcupdown/internal/bot"
	"btcupdown/internal/config"
	"btcupdown/internal/market"
	"btcupdown/internal/models"
	"btcupdown/internal/price"
	"btcupdown/internal/store"
	"btcupdown/internal/telegram"
)

type api struct {
	cfg  *config.Config
	st   *store.Store
	feed price.Feed
	eng  *market.Engine
}

func NewRouter(cfg *config.Config, b *bot.Bot, st *store.Store, feed price.Feed, eng *market.Engine) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery(), gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		// 访问日志不记 query string（避免把密钥之类写进日志）
		path := p.Path
		if i := strings.IndexByte(path, '?'); i >= 0 {
			path = path[:i]
		}
		return fmt.Sprintf("[GIN] %s | %3d | %10v | %15s | %-6s %q\n",
			p.TimeStamp.Format("2006/01/02 15:04:05"), p.StatusCode, p.Latency, p.ClientIP, p.Method, path)
	}))

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// ---------- Telegram webhook（只在 webhook 模式注册，且必须带正确 secret） ----------
	if cfg.Mode == "webhook" {
		r.POST("/webhook/telegram", func(c *gin.Context) {
			got := c.GetHeader("X-Telegram-Bot-Api-Secret-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.Webhook.Secret)) != 1 {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "bad secret"})
				return
			}
			var u telegram.Update
			if err := c.ShouldBindJSON(&u); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "bad update"})
				return
			}
			// 异步处理，尽快 200 回给 Telegram。不能用请求 context：响应返回后它会被取消。
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				b.HandleUpdate(ctx, u)
			}()
			c.JSON(http.StatusOK, gin.H{})
		})
	}

	// ---------- 管理后台 ----------
	a := &api{cfg: cfg, st: st, feed: feed, eng: eng}
	r.GET("/admin", func(c *gin.Context) { c.Redirect(http.StatusFound, "/admin/") })
	admin := r.Group("/admin", adminAuth(cfg))
	{
		admin.GET("/", adminPage)
		admin.POST("/logout", func(c *gin.Context) {
			setAuthCookie(c, "", -1)
			c.JSON(http.StatusOK, gin.H{})
		})
		admin.GET("/api/overview", a.overview)
		admin.GET("/api/report", a.report)
		admin.GET("/api/klines", a.klines)
		admin.GET("/api/players", a.players)
		admin.GET("/api/players/:id", a.playerDetail)
		admin.POST("/api/players/:id/balance", a.adjustBalance)
		admin.GET("/api/orders", a.orders)
		admin.GET("/api/bets", a.bets)
		admin.GET("/api/ledger", a.ledger)
	}
	return r
}

// ---------- 鉴权 ----------

// authToken Cookie 里存的是密钥的哈希，而不是密钥本身。
func authToken(key string) string {
	sum := sha256.Sum256([]byte("btcupdown-admin:" + key))
	return hex.EncodeToString(sum[:])
}

func setAuthCookie(c *gin.Context, v string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: "admin_token", Value: v, Path: "/admin", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: c.Request.TLS != nil,
	})
}

// adminAuth 后台鉴权：
//   - 首次用 /admin/?key=xxx 访问：校验通过后种 Cookie（SameSite=Strict），并 302 去掉 URL 里的 key
//   - 之后靠 Cookie；写操作额外要求 JSON + 同源（防 CSRF）
func adminAuth(cfg *config.Config) gin.HandlerFunc {
	want := authToken(cfg.AdminKey)
	return func(c *gin.Context) {
		if key := c.Query("key"); key != "" {
			if subtle.ConstantTimeCompare([]byte(authToken(key)), []byte(want)) != 1 {
				time.Sleep(500 * time.Millisecond) // 拖慢暴力尝试
				c.String(http.StatusUnauthorized, "401 密钥错误")
				c.Abort()
				return
			}
			setAuthCookie(c, want, 7*86400)
			c.Redirect(http.StatusFound, c.Request.URL.Path)
			c.Abort()
			return
		}
		tok, _ := c.Cookie("admin_token")
		if subtle.ConstantTimeCompare([]byte(tok), []byte(want)) != 1 {
			c.String(http.StatusUnauthorized, "401 未登录。用 /admin/?key=你的admin_key 访问一次即可")
			c.Abort()
			return
		}
		if c.Request.Method != http.MethodGet {
			if !strings.HasPrefix(c.ContentType(), "application/json") || !sameOrigin(c.Request) {
				c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" {
		return true // 非浏览器客户端（curl 等）
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// ---------- 通用 ----------

func reqCtx(c *gin.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.Request.Context(), 8*time.Second)
}

func fail(c *gin.Context, code int, err error) {
	log.Printf("[admin] %s %s: %v", c.Request.Method, c.Request.URL.Path, err)
	c.JSON(code, gin.H{"error": err.Error()})
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("01-02 15:04:05")
}

// ---------- 总览：账务卡片 + 进行中市场 + 规则参数 ----------

type liveRow struct {
	ID         uint    `json:"id"`
	PeriodDate string  `json:"period_date"`
	PeriodNo   int     `json:"period_no"`
	ChatID     int64   `json:"chat"`
	Status     string  `json:"status"`
	Open       float64 `json:"open"`
	Current    float64 `json:"current"`
	ChangePct  float64 `json:"change_pct"`
	RealUp     int64   `json:"real_up"`
	RealDown   int64   `json:"real_down"`
	Seed       int64   `json:"seed"`
	CarryIn    int64   `json:"carry_in"`
	BetCount   int64   `json:"bet_count"`
	Bettors    int64   `json:"bettors"`
	Money      float64 `json:"money"`  // 资金信号
	Signal     float64 `json:"signal"` // 行情信号
	PriceUp    float64 `json:"price_up"`
	PriceDown  float64 `json:"price_down"`
	Deadline   string  `json:"deadline"` // 停止下注时间
	CloseAt    string  `json:"close_at"`
	SecsLeft   int64   `json:"secs_left"` // 距停止下注秒数（<0 = 已停止）
}

func (a *api) overview(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()

	totals, err := a.st.Totals(ctx, a.cfg.Market.FeePercent)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	lives, err := a.st.LiveMarkets(ctx)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	cur, _ := a.feed.Price(ctx, "BTCUSDT")
	now := time.Now()
	rows := make([]liveRow, 0, len(lives))
	for i := range lives {
		m := &lives[i].Market
		bd := a.eng.Breakdown(ctx, m)
		date, no := market.PeriodParts(m.OpenAt, a.cfg.Market.AutoIntervalSec)
		chg := 0.0
		if m.OpenPrice > 0 && bd.Current > 0 {
			chg = (bd.Current - m.OpenPrice) / m.OpenPrice * 100
		}
		dl := a.eng.BetDeadline(m)
		rows = append(rows, liveRow{
			ID: m.ID, PeriodDate: date, PeriodNo: no, ChatID: m.ChatID, Status: string(m.Status),
			Open: m.OpenPrice, Current: bd.Current, ChangePct: chg,
			RealUp: m.TotalUp - m.Seed, RealDown: m.TotalDown - m.Seed, Seed: m.Seed, CarryIn: m.CarryIn,
			BetCount: lives[i].BetCount, Bettors: lives[i].Bettors,
			Money: bd.Money, Signal: bd.Signal, PriceUp: bd.Up, PriceDown: bd.Down,
			Deadline: fmtTime(dl), CloseAt: fmtTime(m.CloseAt),
			SecsLeft: int64(dl.Sub(now).Seconds()),
		})
	}
	mc := a.cfg.Market
	c.JSON(http.StatusOK, gin.H{
		"price":  cur,
		"totals": totals,
		"live":   rows,
		"rules": gin.H{
			"fee_percent":        mc.FeePercent,
			"pool_weight":        mc.PoolWeight,
			"price_signal_scale": mc.PriceSignalScale,
			"price_min":          mc.PriceMin,
			"price_max":          mc.PriceMax,
			"bet_cutoff_sec":     mc.BetCutoffSec,
			"min_bet":            mc.MinBet,
			"max_bet":            mc.MaxBet,
			"seed_amount":        mc.SeedAmount,
			"auto_interval_sec":  mc.AutoIntervalSec,
			"signup_bonus":       a.cfg.SignupBonus,
			"daily_bonus":        a.cfg.DailyBonus,
		},
	})
}

// ---------- 每期报表 ----------

type marketRow struct {
	ID         uint    `json:"id"`
	PeriodDate string  `json:"period_date"`
	PeriodNo   int     `json:"period_no"`
	ChatID     int64   `json:"chat"`
	Open       float64 `json:"open"`
	Close      float64 `json:"close"`
	Outcome    string  `json:"outcome"`
	RealUp     int64   `json:"real_up"`
	RealDown   int64   `json:"real_down"`
	CarryIn    int64   `json:"carry_in"`
	Seed       int64   `json:"seed"`
	Fee        int64   `json:"fee"`
	Payouts    int64   `json:"payouts"`
	CarryOut   int64   `json:"carry_out"`
	PlatformPL int64   `json:"platform_pl"`
	Booked     bool    `json:"booked"` // false = 旧数据，手续费/平台收益为估算
	SettledAt  string  `json:"settled_at"`
}

func (a *api) report(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()
	ms, payouts, err := a.st.SettledMarketStats(ctx, 300)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	rows := make([]marketRow, 0, len(ms))
	for i := range ms {
		m := &ms[i]
		p := payouts[m.ID]
		real := m.RealStaked()
		fee, pl := m.Fee, int64(0)
		if m.Booked {
			// 平台本期收益 = 本期注金 + 滚入 − 返还 − 滚出（= 手续费 − 底仓亏损 ± 取整）
			pl = real + m.CarryIn - p - m.CarryOut
		} else if m.Outcome != models.OutcomeNone {
			fee = real * a.cfg.Market.FeePercent / 100
			pl = fee
		}
		settledAt := ""
		if m.SettledAt != nil {
			settledAt = fmtTime(*m.SettledAt)
		}
		date, no := market.PeriodParts(m.OpenAt, a.cfg.Market.AutoIntervalSec)
		rows = append(rows, marketRow{
			ID: m.ID, PeriodDate: date, PeriodNo: no, ChatID: m.ChatID,
			Open: m.OpenPrice, Close: m.ClosePrice, Outcome: string(m.Outcome),
			RealUp: m.TotalUp - m.Seed, RealDown: m.TotalDown - m.Seed,
			CarryIn: m.CarryIn, Seed: 2 * m.Seed, Fee: fee, Payouts: p, CarryOut: m.CarryOut,
			PlatformPL: pl, Booked: m.Booked, SettledAt: settledAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"markets": rows})
}

// ---------- K 线 ----------

// klineLimits 每个周期拉取的蜡烛数（币安单次上限 1000）。
var klineLimits = map[string]int{
	"1s":  600, // 10 分钟
	"15m": 500, // 约 5 天
	"1h":  500, // 约 21 天
	"4h":  500, // 约 83 天
	"1d":  500, // 约 1.4 年
}

// klines BTC K 线：?interval=1s|15m|1h|4h|1d，一根蜡烛对应一个周期。
// 同时返回 24 小时行情统计和进行中市场的开盘价（图上画参考线）。
func (a *api) klines(c *gin.Context) {
	interval := c.DefaultQuery("interval", "1s")
	limit, ok := klineLimits[interval]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported interval"})
		return
	}
	ctx, cancel := reqCtx(c)
	defer cancel()
	ks, err := a.feed.Klines(ctx, "BTCUSDT", interval, limit, 0)
	if err != nil {
		fail(c, http.StatusBadGateway, err)
		return
	}
	resp := gin.H{"interval": interval, "klines": ks}

	if tf, ok := a.feed.(interface {
		Ticker24h(context.Context, string) (*price.Ticker24h, error)
	}); ok {
		if t, err := tf.Ticker24h(ctx, "BTCUSDT"); err == nil {
			resp["ticker"] = t
		}
	}

	type openLine struct {
		Label string  `json:"label"`
		Chat  int64   `json:"chat"`
		Open  float64 `json:"open"`
	}
	lines := []openLine{}
	if lives, err := a.st.LiveMarkets(ctx); err == nil {
		for _, m := range lives {
			date, no := market.PeriodParts(m.OpenAt, a.cfg.Market.AutoIntervalSec)
			lines = append(lines, openLine{Label: fmt.Sprintf("%s#%d", date[4:], no), Chat: m.ChatID, Open: m.OpenPrice})
		}
	}
	resp["markets"] = lines
	c.JSON(http.StatusOK, resp)
}

// ---------- 玩家 / 注单 / 流水 ----------

type playerRow struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Username    string `json:"username"`
	Balance     int64  `json:"balance"`
	BetCount    int64  `json:"bet_count"`
	TotalStaked int64  `json:"total_staked"`
	TotalPayout int64  `json:"total_payout"`
	WonCount    int64  `json:"won_count"`
	LostCount   int64  `json:"lost_count"`
	ActiveCount int64  `json:"active_count"`
	NetPL       int64  `json:"net_pl"`
	CreatedAt   string `json:"created_at"`
}

func toPlayerRow(u store.UserRow) playerRow {
	return playerRow{
		ID: u.ID, Name: u.DisplayName, Username: u.Username,
		Balance: u.Balance, BetCount: u.BetCount, TotalStaked: u.TotalStaked,
		TotalPayout: u.TotalPayout, WonCount: u.WonCount, LostCount: u.LostCount,
		ActiveCount: u.ActiveCount, NetPL: u.NetPL, CreatedAt: fmtTime(u.CreatedAt),
	}
}

type orderRow struct {
	ID         uint    `json:"id"`
	UserID     int64   `json:"user_id"`
	User       string  `json:"user"`
	Side       string  `json:"side"`
	Amount     int64   `json:"amount"`
	Price      float64 `json:"price"`
	Shares     float64 `json:"shares"`
	Status     string  `json:"status"`
	Payout     int64   `json:"payout"`
	PeriodDate string  `json:"period_date"`
	PeriodNo   int     `json:"period_no"`
	ChatID     int64   `json:"chat"`
	CreatedAt  string  `json:"created_at"`
}

func displayName(id int64, name, username string) string {
	if name != "" {
		return name
	}
	if username != "" {
		return "@" + username
	}
	return strconv.FormatInt(id, 10)
}

func (a *api) betRows(ds []store.BetDetail) []orderRow {
	rows := make([]orderRow, 0, len(ds))
	for _, d := range ds {
		date, no := market.PeriodParts(d.MarketOpenAt, a.cfg.Market.AutoIntervalSec)
		rows = append(rows, orderRow{
			ID: d.ID, UserID: d.UserID, User: displayName(d.UserID, d.DisplayName, d.Username),
			Side: string(d.Side), Amount: d.Amount, Price: d.Price, Shares: d.Shares,
			Status: string(d.Status), Payout: d.Payout, PeriodDate: date, PeriodNo: no,
			ChatID: d.ChatID, CreatedAt: fmtTime(d.CreatedAt),
		})
	}
	return rows
}

type ledgerRow struct {
	ID           uint   `json:"id"`
	UserID       int64  `json:"user_id"`
	User         string `json:"user"`
	Type         string `json:"type"`
	Amount       int64  `json:"amount"`
	BalanceAfter int64  `json:"balance_after"`
	OperatorID   int64  `json:"operator"`
	Note         string `json:"note"`
	CreatedAt    string `json:"created_at"`
}

func ledgerRows(ts []store.TxDetail) []ledgerRow {
	rows := make([]ledgerRow, 0, len(ts))
	for _, t := range ts {
		rows = append(rows, ledgerRow{
			ID: t.ID, UserID: t.UserID, User: displayName(t.UserID, t.DisplayName, t.Username),
			Type: string(t.Type), Amount: t.Amount, BalanceAfter: t.BalanceAfter,
			OperatorID: t.OperatorID, Note: t.Note, CreatedAt: fmtTime(t.CreatedAt),
		})
	}
	return rows
}

func (a *api) players(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()
	users, err := a.st.UsersWithStats(ctx)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	rows := make([]playerRow, 0, len(users))
	for _, u := range users {
		rows = append(rows, toPlayerRow(u))
	}
	c.JSON(http.StatusOK, gin.H{"players": rows})
}

func parseUserID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return 0, false
	}
	return id, true
}

// playerDetail 玩家下钻：档案 + 下注记录 + 资金流水。
func (a *api) playerDetail(c *gin.Context) {
	userID, ok := parseUserID(c)
	if !ok {
		return
	}
	ctx, cancel := reqCtx(c)
	defer cancel()
	u, err := a.st.UserWithStats(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	bets, err := a.st.UserBets(ctx, userID, 200)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	txs, err := a.st.Transactions(ctx, userID, 200)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": toPlayerRow(*u), "bets": a.betRows(bets), "ledger": ledgerRows(txs)})
}

// adjustBalance 后台调整余额：delta > 0 上分，delta < 0 下分；必须填写备注，写入资金流水。
func (a *api) adjustBalance(c *gin.Context) {
	userID, ok := parseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Delta int64  `json:"delta"`
		Note  string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Delta == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "delta_required"})
		return
	}
	if req.Delta > 1_000_000_000 || req.Delta < -1_000_000_000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "delta_too_large"})
		return
	}
	req.Note = strings.TrimSpace(req.Note)
	if req.Note == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "note_required"})
		return
	}
	if len([]rune(req.Note)) > 200 {
		req.Note = string([]rune(req.Note)[:200])
	}
	ctx, cancel := reqCtx(c)
	defer cancel()
	u, err := a.st.AdjustBalance(ctx, userID, req.Delta, models.TxTypeAdminAdjust, 0, req.Note)
	switch {
	case errors.Is(err, store.ErrInsufficientBalance):
		c.JSON(http.StatusBadRequest, gin.H{"error": "insufficient_balance"})
		return
	case errors.Is(err, store.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	case err != nil:
		fail(c, http.StatusInternalServerError, err)
		return
	}
	log.Printf("[admin] balance adjust user=%d delta=%d note=%q balance=%d", userID, req.Delta, req.Note, u.Balance)
	c.JSON(http.StatusOK, gin.H{"balance": u.Balance})
}

func (a *api) orders(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()
	bets, err := a.st.ActiveBets(ctx)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"orders": a.betRows(bets)})
}

func (a *api) bets(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()
	bets, err := a.st.RecentBets(ctx, 300)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"bets": a.betRows(bets)})
}

func (a *api) ledger(c *gin.Context) {
	ctx, cancel := reqCtx(c)
	defer cancel()
	txs, err := a.st.Transactions(ctx, 0, 300)
	if err != nil {
		fail(c, http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ledger": ledgerRows(txs)})
}

// adminPage 后台首页（内嵌单文件，无外部依赖）。
func adminPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Frame-Options", "DENY")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(adminHTML))
}
