// Package bot Telegram 群交互层：命令解析、注册用户、下注入口、盘口看板、结算播报。
package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"btcupdown/internal/config"
	"btcupdown/internal/market"
	"btcupdown/internal/models"
	"btcupdown/internal/price"
	"btcupdown/internal/store"
	"btcupdown/internal/telegram"
)

type Bot struct {
	cfg    *config.Config
	tg     *telegram.Client
	st     *store.Store
	engine *market.Engine
	feed   price.Feed
}

func New(cfg *config.Config, tg *telegram.Client, st *store.Store, engine *market.Engine, feed price.Feed) *Bot {
	return &Bot{cfg: cfg, tg: tg, st: st, engine: engine, feed: feed}
}

// SetEngine 解决 Bot↔Engine 循环依赖：先建 Bot，再注入引擎。
func (b *Bot) SetEngine(e *market.Engine) { b.engine = e }

const divider = "────────────────"

// HandleUpdate 每条 Telegram 更新的入口（命令消息 + 内联按钮回调）。
func (b *Bot) HandleUpdate(ctx context.Context, u telegram.Update) {
	if u.CallbackQuery != nil {
		b.handleCallback(ctx, u.CallbackQuery)
		return
	}
	msg := u.Message
	if msg == nil || msg.Chat == nil {
		return
	}
	// 群升级为超级群：把该群所有关联数据迁移到新 chat id
	if msg.MigrateFromChatID != 0 && msg.MigrateFromChatID != msg.Chat.ID {
		if err := b.st.MigrateChat(ctx, msg.MigrateFromChatID, msg.Chat.ID); err != nil {
			log.Printf("[bot] chat migrate %d → %d failed: %v", msg.MigrateFromChatID, msg.Chat.ID, err)
		} else {
			log.Printf("[bot] chat migrated: %d → %d", msg.MigrateFromChatID, msg.Chat.ID)
		}
	}
	if msg.From == nil || !strings.HasPrefix(msg.Text, "/") {
		return
	}
	log.Printf("[bot] cmd %q from %d in %d", msg.Text, msg.From.ID, msg.Chat.ID)
	b.registerUser(ctx, msg.From, msg.Chat.ID)
	cmd, args := splitCommand(msg.Text)
	chatID, userID := msg.Chat.ID, msg.From.ID
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}

	var reply string
	switch cmd {
	// ---- 玩家命令（英文为主，中文别名静默兼容）----
	case "start", "help", "开始", "帮助", "玩法":
		reply = b.helpText()
	case "odds", "market", "status", "board", "盘口", "盘口价", "赔率", "行情盘口":
		b.sendOdds(ctx, chatID)
		return
	case "price", "ping", "btc", "价格", "行情":
		reply = b.handlePrice(ctx)
	case "balance", "me", "余额", "查余额":
		reply = b.handleBalance(ctx, userID)
	case "daily", "sign", "签到":
		reply = b.handleDaily(ctx, userID)
	case "up", "upbet", "押涨", "涨":
		reply = b.handleBet(ctx, chatID, msg.From, models.BetSideUp, arg)
	case "down", "downbet", "押跌", "跌":
		reply = b.handleBet(ctx, chatID, msg.From, models.BetSideDown, arg)
	case "rank", "top", "排行", "排行榜":
		reply = b.handleRank(ctx)
	// ---- 管理员命令 ----
	case "open", "new", "开盘":
		reply = b.handleOpen(ctx, chatID, userID, arg)
	case "auto", "自动":
		reply = b.handleAuto(ctx, chatID, userID, arg)
	case "deposit", "add", "recharge", "charge", "充值", "上积分":
		reply = b.handleDeposit(ctx, msg, args)
	case "withdraw", "下积分", "提现", "下分":
		reply = b.handleWithdraw(ctx, msg, args)
	default:
		log.Printf("[bot] 忽略命令: %q from %d in %d", msg.Text, userID, chatID)
		return
	}
	if reply != "" {
		b.send(ctx, chatID, reply)
	}
}

// ---------- 格式化工具 ----------

// fmtInt 千分位整数：12345 → 12,345
func fmtInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		return "-" + s
	}
	return s
}

// fmtUSD 千分位两位小数：59471.7 → 59,471.70
func fmtUSD(p float64) string {
	neg := p < 0
	if neg {
		p = -p
	}
	whole := int64(p)
	cents := int64((p-float64(whole))*100 + 0.5)
	if cents >= 100 {
		whole, cents = whole+1, cents-100
	}
	s := fmt.Sprintf("%s.%02d", fmtInt(whole), cents)
	if neg {
		return "-" + s
	}
	return s
}

// signedUSD 带符号与涨跌图标：+12.30 📈
func signedUSD(d float64) string {
	if d >= 0 {
		return "+" + fmtUSD(d) + " 📈"
	}
	return fmtUSD(d) + " 📉"
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	if d <= 0 {
		return "0s"
	}
	m, s := int(d.Minutes()), int(d.Seconds())%60
	if m >= 60 {
		return fmt.Sprintf("%dh%02dm", m/60, m%60)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// roundTitle 期号短标题：第250期
func (b *Bot) roundTitle(m *models.Market) string {
	_, no := market.PeriodParts(m.OpenAt, b.cfg.Market.AutoIntervalSec)
	return fmt.Sprintf("第%d期", no)
}

// roundSpan 期次时间段：11-30 20:45 – 20:50
func roundSpan(m *models.Market) string {
	return m.OpenAt.Format("01-02 15:04") + " – " + m.CloseAt.Format("15:04")
}

// quickAmount 快捷下注按钮的金额（100，受单注上下限约束）。
func (b *Bot) quickAmount() int64 {
	a := int64(100)
	if a < b.cfg.Market.MinBet {
		a = b.cfg.Market.MinBet
	}
	if a > b.cfg.Market.MaxBet {
		a = b.cfg.Market.MaxBet
	}
	return a
}

// timeLeft 距停止下注：⏳ 距停止下注 2m30s / ⏳ 已停止下注，等待结算
func (b *Bot) timeLeft(m *models.Market) string {
	left := time.Until(b.engine.BetDeadline(m))
	if left <= 0 {
		return "⏳ 已停止下注，等待结算"
	}
	return "⏳ 距停止下注 <b>" + fmtDur(left) + "</b>"
}

func sideLabel(s models.BetSide) string {
	if s == models.BetSideDown {
		return "📉 押跌"
	}
	return "📈 押涨"
}

// ---------- 实时盘口看板 ----------

// oddsKeyboard 看板按钮：快捷下注 + 刷新。
func (b *Bot) oddsKeyboard(refreshInPlace bool) *telegram.InlineKeyboardMarkup {
	q := b.quickAmount()
	refresh := telegram.InlineKeyboardButton{Text: "🔄 刷新盘口", CallbackData: "odds"}
	if !refreshInPlace {
		refresh = telegram.InlineKeyboardButton{Text: "📊 实时盘口", CallbackData: "odds:new"}
	}
	return &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
		{
			{Text: fmt.Sprintf("📈 押涨 %d", q), CallbackData: "pre:up"},
			{Text: fmt.Sprintf("📉 押跌 %d", q), CallbackData: "pre:down"},
		},
		{refresh},
	}}
}

// oddsText 盘口看板正文：盘口价 / 份数 / 若此刻结算的回报，一目了然。
func (b *Bot) oddsText(ctx context.Context, m *models.Market) string {
	q := b.quickAmount()
	bd := b.engine.Board(ctx, m, q)
	var sb strings.Builder
	fmt.Fprintf(&sb, "🎯 <b>实时盘口 · %s</b>\n", b.roundTitle(m))
	fmt.Fprintf(&sb, "<i>%s · 更新于 %s</i>\n\n", roundSpan(m), time.Now().Format("15:04:05"))

	if cur := bd.Breakdown.Current; cur > 0 {
		fmt.Fprintf(&sb, "📊 BTC <code>%s</code>  较开盘 <b>%s</b>\n", fmtUSD(cur), signedUSD(cur-m.OpenPrice))
	}
	fmt.Fprintf(&sb, "📌 开盘价 <code>%s</code>\n", fmtUSD(m.OpenPrice))
	sb.WriteString(b.timeLeft(m) + "\n\n")

	// 等宽表格（涨/跌、价格、份数、回报）
	fmt.Fprintf(&sb, "<pre>    价格   份数    押%d回报\n", q)
	for _, row := range []struct {
		name string
		qt   market.Quote
	}{{"涨", bd.Up}, {"跌", bd.Down}} {
		fmt.Fprintf(&sb, "%s  %-6s %-7s %s ×%.2f\n", row.name,
			fmt.Sprintf("%.2f", row.qt.Price), fmt.Sprintf("%.0f", row.qt.Shares),
			fmtInt(row.qt.Payout), row.qt.Multiple)
	}
	sb.WriteString("</pre>\n")

	fmt.Fprintf(&sb, "💰 资金  涨 <b>%s</b> · 跌 <b>%s</b>\n", fmtInt(m.TotalUp-m.Seed), fmtInt(m.TotalDown-m.Seed))
	if m.CarryIn > 0 {
		fmt.Fprintf(&sb, "🎁 滚存奖金 <b>+%s</b>\n", fmtInt(m.CarryIn))
	}
	fmt.Fprintf(&sb, "\n<i>回报 = 押 %d 若此刻结算的总返还（含本金）。价格随资金与行情实时变化，以下单确认时为准。</i>", q)
	return sb.String()
}

// sendOdds 发送一条新的盘口看板。
func (b *Bot) sendOdds(ctx context.Context, chatID int64) {
	m, err := b.engine.Market(ctx, chatID)
	if err != nil {
		b.send(ctx, chatID, "⚪ 当前没有进行中的竞猜，等下一期开盘吧～")
		return
	}
	if err := b.tg.SendMessageWithKeyboard(ctx, chatID, b.oddsText(ctx, m), b.oddsKeyboard(true)); err != nil {
		log.Printf("[bot] send odds: %v", err)
	}
}

// ---------- 各命令实现 ----------

func (b *Bot) helpText() string {
	mins := b.cfg.Market.AutoIntervalSec / 60
	if mins < 1 {
		mins = 1
	}
	return "🎲 <b>BTC 涨跌竞猜 · 玩法</b>\n\n" +
		"<b>📌 常用命令</b>\n" +
		"<code>/up 100</code> 押涨　<code>/down 100</code> 押跌\n" +
		"<code>/odds</code> 实时盘口　<code>/balance</code> 余额\n" +
		"<code>/daily</code> 签到 +" + fmtInt(b.cfg.DailyBonus) + "　<code>/rank</code> 排行　<code>/price</code> BTC 价格\n\n" +

		"<b>🎯 怎么赢</b>\n" +
		fmt.Sprintf("每期 %d 分钟，收盘价 &gt; 开盘价 → 押涨赢；跌或平 → 押跌赢。\n\n", mins) +

		"<b>💹 盘口价</b>\n" +
		fmt.Sprintf("范围 %.2f ~ %.2f，由双方资金和 BTC 走势实时决定，<b>下单瞬间锁定</b>。\n",
			b.cfg.Market.PriceMin, b.cfg.Market.PriceMax) +
		"份数 = 注额 ÷ 盘口价，价格越低份数越多。\n" +
		"发 <code>/odds</code> 随时查看盘口和预计回报。\n\n" +

		"<b>💰 怎么分钱</b>\n" +
		"奖池 = 全部注金 + 上期滚存 − " + strconv.FormatInt(b.cfg.Market.FeePercent, 10) + "% 手续费\n" +
		"赢家<b>先拿回本金</b>，剩余奖池按<b>份数</b>瓜分。\n" +
		"无人押中 → 奖池滚存到下一期；行情异常 → 流局全额退款。\n" +
		b.cutoffNote() + "\n" +
		"💳 充值 / 提现请联系群管理员"
}

func (b *Bot) cutoffNote() string {
	if b.cfg.Market.BetCutoffSec > 0 {
		return fmt.Sprintf("收盘前 <b>%d 秒</b>停止下注。\n", b.cfg.Market.BetCutoffSec)
	}
	return ""
}

func (b *Bot) handlePrice(ctx context.Context) string {
	p, err := b.feed.Price(ctx, "BTCUSDT")
	if err != nil {
		return "⚠️ 获取行情失败，请稍后再试"
	}
	return fmt.Sprintf("📊 <b>BTC/USDT</b>  <code>%s</code>\n<i>盘口价请发 /odds</i>", fmtUSD(p))
}

func (b *Bot) handleBalance(ctx context.Context, userID int64) string {
	u, err := b.st.GetUser(ctx, userID)
	if err != nil {
		return "⚠️ 查询失败，请先发 /start"
	}
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	return fmt.Sprintf("💰 <b>%s</b>\n余额 <b>%s</b> 积分", html.EscapeString(name), fmtInt(u.Balance))
}

func (b *Bot) handleOpen(ctx context.Context, chatID, userID int64, arg string) string {
	if !b.cfg.IsAdmin(userID) {
		return "⛔ 仅管理员可开盘"
	}
	if chatID > 0 {
		return "⚠️ 请在群里开盘"
	}
	var dur int64
	if arg != "" {
		d, err := strconv.ParseInt(arg, 10, 64)
		if err != nil || d < 10 || d > 86400 {
			return "⚠️ 时长参数无效（10 ~ 86400 秒），用法：<code>/open 60</code>"
		}
		if d <= b.cfg.Market.BetCutoffSec {
			return fmt.Sprintf("⚠️ 时长必须大于停止下注提前量（%d 秒）", b.cfg.Market.BetCutoffSec)
		}
		dur = d
	}
	if _, err := b.engine.Open(ctx, chatID, userID, dur); err != nil {
		return "⚠️ " + html.EscapeString(err.Error())
	}
	// 开盘播报已由引擎回调发出；管理员手动开盘 = 本群需要持续竞猜，顺手开启自动开盘
	if b.cfg.AutoOpenEnabled() {
		if err := b.st.SetAutoEnabled(ctx, chatID, true); err == nil {
			return fmt.Sprintf("⏰ 自动开盘已开启：每 %d 分钟一期（<code>/auto off</code> 关闭）",
				max(1, b.cfg.Market.AutoIntervalSec/60))
		}
	}
	return ""
}

// handleAuto 查看/设置本群自动开盘（仅管理员）。
func (b *Bot) handleAuto(ctx context.Context, chatID, userID int64, arg string) string {
	if !b.cfg.IsAdmin(userID) {
		return "⛔ 仅管理员可设置"
	}
	if chatID > 0 {
		return "⚠️ 请在群里设置"
	}
	desc := fmt.Sprintf("每 %d 分钟一期，整点对齐", max(1, b.cfg.Market.AutoIntervalSec/60))
	switch arg {
	case "on":
		if err := b.st.SetAutoEnabled(ctx, chatID, true); err != nil {
			return "⚠️ 设置失败"
		}
		if !b.cfg.AutoOpenEnabled() {
			return "⚠️ 已记录开启，但配置里的自动开盘总开关（market.auto_open）是关闭的，不会生效"
		}
		return "✅ 自动开盘已开启 · " + desc
	case "off":
		if err := b.st.SetAutoEnabled(ctx, chatID, false); err != nil {
			return "⚠️ 设置失败"
		}
		return "✅ 自动开盘已关闭（当前这期照常结算）"
	case "", "status":
		c, err := b.st.GetChatSetting(ctx, chatID)
		if err != nil || !c.AutoEnabled {
			return "自动开盘：<b>关闭</b>（<code>/auto on</code> 开启）"
		}
		return "自动开盘：<b>开启</b> · " + desc
	default:
		return "用法：<code>/auto on</code> | <code>/auto off</code> | <code>/auto</code>"
	}
}

// handleBet /up 100：金额有效 → 发确认预览；无金额 → 发盘口看板。
func (b *Bot) handleBet(ctx context.Context, chatID int64, from *telegram.User, side models.BetSide, arg string) string {
	amount, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || amount <= 0 {
		b.sendOdds(ctx, chatID)
		return ""
	}
	return b.sendBetPreview(ctx, chatID, from, side, amount)
}

// sendBetPreview 买入确认预览（含预计回报）+ 确认按钮。返回非空表示需要普通回复（出错或回退直下）。
func (b *Bot) sendBetPreview(ctx context.Context, chatID int64, from *telegram.User, side models.BetSide, amount int64) string {
	m, err := b.engine.Market(ctx, chatID)
	if err != nil {
		return "⚪ 当前没有进行中的竞猜，等下一期开盘吧～"
	}
	if amount < b.cfg.Market.MinBet || amount > b.cfg.Market.MaxBet {
		return fmt.Sprintf("⚠️ 单注需在 %s ~ %s 之间", fmtInt(b.cfg.Market.MinBet), fmtInt(b.cfg.Market.MaxBet))
	}
	if !time.Now().Before(b.engine.BetDeadline(m)) {
		return "⏳ " + market.ErrBetClosed.Error()
	}
	bd := b.engine.Board(ctx, m, amount)
	q := bd.Up
	if side == models.BetSideDown {
		q = bd.Down
	}
	name, label := "up", "涨"
	if side == models.BetSideDown {
		name, label = "down", "跌"
	}
	preview := fmt.Sprintf("🧾 <b>确认下单 · %s</b>\n%s\n"+
		"%s <b>%s</b> 积分\n"+
		"💹 盘口价 <b>%.2f</b> → <b>%.0f</b> 份\n"+
		"💰 若此刻结算 ≈ <b>%s</b>（×%.2f）\n"+
		"%s\n\n"+
		"<i>按点击确认时的最新价成交 · 手续费 %d%%</i>",
		b.roundTitle(m), divider, sideLabel(side), fmtInt(amount),
		q.Price, q.Shares, fmtInt(q.Payout), q.Multiple, b.timeLeft(m), b.cfg.Market.FeePercent)
	kb := &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{{
		{Text: fmt.Sprintf("✅ 确认押%s %s", label, fmtInt(amount)), CallbackData: fmt.Sprintf("bet:%s:%d", name, amount)},
		{Text: "❌ 取消", CallbackData: "betcancel"},
	}}}
	if serr := b.tg.SendMessageWithKeyboard(ctx, chatID, preview, kb); serr != nil {
		// 按钮消息发送失败（老客户端等），退回直接下注
		log.Printf("[bot] send preview fallback: %v", serr)
		bet, m2, berr := b.engine.Bet(ctx, chatID, from.ID, side, amount)
		if berr != nil {
			return "⚠️ " + berr.Error()
		}
		return b.betReceipt(ctx, from, bet, m2)
	}
	return ""
}

// handleCallback 内联按钮回调入口。
func (b *Bot) handleCallback(ctx context.Context, cb *telegram.CallbackQuery) {
	if cb == nil || cb.From == nil || cb.Message == nil || cb.Message.Chat == nil {
		return
	}
	chatID, msgID := cb.Message.Chat.ID, cb.Message.MessageID
	parts := strings.Split(cb.Data, ":")

	switch {
	case cb.Data == "odds": // 原地刷新看板
		m, err := b.engine.Market(ctx, chatID)
		if err != nil {
			_ = b.tg.EditMessageText(ctx, chatID, msgID, "⚪ 本期已结束，等下一期开盘吧～")
			_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "本期已结束")
			return
		}
		_ = b.tg.EditMessageTextWithKeyboard(ctx, chatID, msgID, b.oddsText(ctx, m), b.oddsKeyboard(true))
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "✅ 已刷新")

	case cb.Data == "odds:new": // 开盘播报上的按钮：发一条新的看板
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "")
		b.sendOdds(ctx, chatID)

	case parts[0] == "pre" && len(parts) == 2: // 快捷下注：发确认预览
		side := models.BetSide(parts[1])
		if !side.Valid() {
			_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "⚠️ 参数错误")
			return
		}
		b.registerUser(ctx, cb.From, chatID)
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "")
		if reply := b.sendBetPreview(ctx, chatID, cb.From, side, b.quickAmount()); reply != "" {
			b.send(ctx, chatID, reply)
		}

	case parts[0] == "betcancel":
		_ = b.tg.EditMessageText(ctx, chatID, msgID, "✖️ 已取消")
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "已取消")

	case parts[0] == "bet" && len(parts) == 3:
		side := models.BetSide(parts[1])
		amount, err := strconv.ParseInt(parts[2], 10, 64)
		// 回调数据可被客户端伪造：方向与金额都要校验
		if err != nil || amount <= 0 || !side.Valid() {
			_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "⚠️ 参数错误")
			return
		}
		// 点击按钮者即下注者（谁点谁的注）
		b.registerUser(ctx, cb.From, chatID)
		bet, m, berr := b.engine.Bet(ctx, chatID, cb.From.ID, side, amount)
		if berr != nil {
			_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "❌ "+berr.Error())
			if errors.Is(berr, market.ErrBetClosed) || errors.Is(berr, market.ErrNoOpenMarket) {
				_ = b.tg.EditMessageText(ctx, chatID, msgID, "⌛ 本期已停止下注，该确认按钮已失效")
			}
			return
		}
		_ = b.tg.EditMessageText(ctx, chatID, msgID, b.betReceipt(ctx, cb.From, bet, m))
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, fmt.Sprintf("✅ 已按 %.2f 成交", bet.Price))

	default:
		_ = b.tg.AnswerCallbackQuery(ctx, cb.ID, "")
	}
}

// betReceipt 下注成功回执。
func (b *Bot) betReceipt(ctx context.Context, from *telegram.User, bet *models.Bet, m *models.Market) string {
	balance := "-"
	if u, err := b.st.GetUser(ctx, from.ID); err == nil {
		balance = fmtInt(u.Balance)
	}
	// 成交后的最新盘口：重新读库（期间可能有别人下注）
	m2 := *m
	if fresh, err := b.st.GetOpenMarket(ctx, m.ChatID); err == nil && fresh.ID == m.ID {
		m2 = *fresh
	}
	bd := b.engine.Breakdown(ctx, &m2)
	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ <b>下单成功</b> · %s\n", mention(from.ID, from.Username, from.FirstName))
	fmt.Fprintf(&sb, "%s <b>%s</b> @ <b>%.2f</b> → <b>%.0f</b> 份\n", sideLabel(bet.Side), fmtInt(bet.Amount), bet.Price, bet.Shares)
	sb.WriteString(divider + "\n")
	fmt.Fprintf(&sb, "🏆 %s · 开盘 <code>%s</code>\n", b.roundTitle(m), fmtUSD(m.OpenPrice))
	if bd.Current > 0 {
		fmt.Fprintf(&sb, "📊 BTC <code>%s</code>（%s）\n", fmtUSD(bd.Current), signedUSD(bd.Current-m.OpenPrice))
	}
	fmt.Fprintf(&sb, "💹 最新盘口  涨 <b>%.2f</b> · 跌 <b>%.2f</b>\n", bd.Up, bd.Down)
	fmt.Fprintf(&sb, "💰 余额 <b>%s</b>\n%s", balance, b.timeLeft(m))
	return sb.String()
}

// ---------- 充值 / 提现（管理员私聊） ----------

// parseAmountTarget 解析 "/命令 金额 @用户"（也兼容 "金额 用户ID" 与旧顺序 "@用户 金额"）。
func (b *Bot) parseAmountTarget(cmd string, args []string) (target string, amount int64, errReply string) {
	usage := fmt.Sprintf("用法：<code>/%s 500 @用户名</code> 或 <code>/%s 500 用户ID</code>", cmd, cmd)
	if len(args) != 2 {
		return "", 0, usage
	}
	a, aErr := strconv.ParseInt(args[0], 10, 64)
	a2, bErr := strconv.ParseInt(args[1], 10, 64)
	switch {
	case aErr == nil:
		target, amount = args[1], a
	case bErr == nil:
		target, amount = args[0], a2
	default:
		return "", 0, "⚠️ 金额无效（1 ~ 1,000,000）"
	}
	if amount <= 0 || amount > 1000000 {
		return "", 0, "⚠️ 金额无效（1 ~ 1,000,000）"
	}
	if target == "" {
		return "", 0, "⚠️ 目标用户无效"
	}
	return target, amount, ""
}

// resolveTarget 按 @用户名 或 用户ID 查找已注册用户。
func (b *Bot) resolveTarget(ctx context.Context, target string) (*models.User, string) {
	if strings.HasPrefix(target, "@") {
		u, err := b.st.GetUserByUsername(ctx, target)
		if err != nil {
			return nil, "⚠️ 找不到 " + html.EscapeString(target) + "（对方需先在群里发过 /start）"
		}
		return u, ""
	}
	id, err := strconv.ParseInt(target, 10, 64)
	if err != nil || id <= 0 {
		return nil, "⚠️ 目标无效：用 @用户名 或 用户ID"
	}
	u, err := b.st.GetUser(ctx, id)
	if err != nil {
		return nil, "⚠️ 用户 " + strconv.FormatInt(id, 10) + " 尚未注册（需先在群里发过 /start）"
	}
	return u, ""
}

func (b *Bot) handleDeposit(ctx context.Context, msg *telegram.Message, args []string) string {
	if !b.cfg.IsAdmin(msg.From.ID) {
		return "⛔ 仅管理员可充值"
	}
	if msg.Chat.ID != msg.From.ID {
		return "💡 充值请在我的私聊中操作：<code>/deposit 500 @用户名</code>"
	}
	target, amount, errReply := b.parseAmountTarget("deposit", args)
	if errReply != "" {
		return errReply
	}
	u, errReply := b.resolveTarget(ctx, target)
	if errReply != "" {
		return errReply
	}
	u2, err := b.st.AdjustBalance(ctx, u.ID, amount, models.TxTypeDeposit, msg.From.ID, "Bot 私聊充值")
	if err != nil {
		return "⚠️ 充值失败，请稍后重试"
	}
	go b.announceBalanceChange(u.ID, amount, u2.Balance, true)
	return fmt.Sprintf("✅ <b>充值成功</b>\n%s <b>+%s</b>\n💰 余额 <b>%s</b>\n<i>已在用户所在群播报并私信通知</i>",
		mention(u.ID, u.Username, u.DisplayName), fmtInt(amount), fmtInt(u2.Balance))
}

func (b *Bot) handleWithdraw(ctx context.Context, msg *telegram.Message, args []string) string {
	if !b.cfg.IsAdmin(msg.From.ID) {
		return "⛔ 仅管理员可提现"
	}
	if msg.Chat.ID != msg.From.ID {
		return "💡 提现请在我的私聊中操作：<code>/withdraw 500 @用户名</code>"
	}
	target, amount, errReply := b.parseAmountTarget("withdraw", args)
	if errReply != "" {
		return errReply
	}
	u, errReply := b.resolveTarget(ctx, target)
	if errReply != "" {
		return errReply
	}
	u2, err := b.st.AdjustBalance(ctx, u.ID, -amount, models.TxTypeWithdraw, msg.From.ID, "Bot 私聊提现")
	if err != nil {
		if errors.Is(err, store.ErrInsufficientBalance) {
			return fmt.Sprintf("⚠️ %s 余额不足（当前 %s，需扣 %s）",
				mention(u.ID, u.Username, u.DisplayName), fmtInt(u.Balance), fmtInt(amount))
		}
		return "⚠️ 提现失败，请稍后重试"
	}
	go b.announceBalanceChange(u.ID, amount, u2.Balance, false)
	return fmt.Sprintf("✅ <b>提现成功</b>\n%s <b>-%s</b>\n💰 余额 <b>%s</b>\n<i>已在用户所在群播报并私信通知</i>",
		mention(u.ID, u.Username, u.DisplayName), fmtInt(amount), fmtInt(u2.Balance))
}

// announceBalanceChange 充值/提现播报：用户出现过的每个群 + 私信用户本人。
func (b *Bot) announceBalanceChange(userID, amount, balance int64, deposit bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	u, err := b.st.GetUser(ctx, userID)
	if err != nil {
		return
	}
	who := mention(u.ID, u.Username, u.DisplayName)
	title, sign, dmVerb := "💸 <b>提现到账</b>", "-", "管理员为你办理了提现"
	if deposit {
		title, sign, dmVerb = "💰 <b>充值到账</b>", "+", "管理员为你充值"
	}
	groupText := fmt.Sprintf("%s\n%s <b>%s%s</b> 积分 · 余额 <b>%s</b>", title, who, sign, fmtInt(amount), fmtInt(balance))
	dmText := fmt.Sprintf("%s <b>%s%s</b> 积分\n💰 当前余额 <b>%s</b>", dmVerb, sign, fmtInt(amount), fmtInt(balance))

	chats, err := b.st.UserChats(ctx, userID)
	if err != nil {
		log.Printf("[bot] user chats %d: %v", userID, err)
	}
	announced := 0
	for _, chatID := range chats {
		if chatID >= 0 {
			continue // 只播报到群
		}
		if serr := b.tg.SendMessage(ctx, chatID, groupText); serr != nil {
			log.Printf("[bot] announce chat %d: %v", chatID, serr)
		} else {
			announced++
		}
	}
	if derr := b.tg.SendMessage(ctx, userID, dmText); derr != nil {
		log.Printf("[bot] dm user %d: %v（可能未 /start 过 Bot）", userID, derr)
	}
	log.Printf("[bot] balance change user=%d amount=%s%d balance=%d announced_in=%d group(s)",
		userID, sign, amount, balance, announced)
}

func (b *Bot) handleDaily(ctx context.Context, userID int64) string {
	if b.cfg.DailyBonus <= 0 {
		return "签到功能未开启"
	}
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	ok, err := b.st.ClaimDaily(ctx, userID, dayStart, b.cfg.DailyBonus)
	if err != nil {
		return "⚠️ 签到失败，请稍后重试"
	}
	if !ok {
		return "😌 今天已经签到过了，明天再来～"
	}
	balance := "-"
	if u, gerr := b.st.GetUser(ctx, userID); gerr == nil {
		balance = fmtInt(u.Balance)
	}
	return fmt.Sprintf("🎁 签到成功 <b>+%s</b>\n💰 余额 <b>%s</b>", fmtInt(b.cfg.DailyBonus), balance)
}

func (b *Bot) handleRank(ctx context.Context) string {
	us, err := b.st.TopUsers(ctx, 10)
	if err != nil || len(us) == 0 {
		return "暂无数据"
	}
	medals := []string{"🥇", "🥈", "🥉"}
	var sb strings.Builder
	sb.WriteString("🏆 <b>余额排行榜</b>\n" + divider + "\n")
	for i, u := range us {
		name := u.DisplayName
		if name == "" {
			name = u.Username
		}
		if name == "" {
			name = strconv.FormatInt(u.ID, 10)
		}
		rank := fmt.Sprintf(" %d.", i+1)
		if i < len(medals) {
			rank = medals[i]
		}
		fmt.Fprintf(&sb, "%s %s — <b>%s</b>\n", rank, html.EscapeString(name), fmtInt(u.Balance))
	}
	return sb.String()
}

// ---------- 开盘广告语（随机轮换） ----------

var openSlogans = []string{
	"🚀 抓住每一波行情，下一个预言家就是你！",
	"⚡ 涨跌几分钟，胜负一念间！",
	"💰 早买低价份额，赢在起跑线！",
	"🔥 多空对决，谁是今日预言家？",
	"🎯 精准预判，让积分滚雪球！",
}

// ---------- market.Notifier 实现（引擎回调） ----------

// NotifyMarketOpened 开盘播报：广告图（若配置）+ 简洁信息卡 + 快捷按钮。
func (b *Bot) NotifyMarketOpened(chatID int64, m *models.Market) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adminContact := "群管理员"
	if len(b.cfg.AdminIDs) > 0 {
		if u, err := b.st.GetUser(ctx, b.cfg.AdminIDs[0]); err == nil {
			adminContact = mention(u.ID, u.Username, u.DisplayName)
		} else {
			adminContact = fmt.Sprintf("<a href=\"tg://user?id=%d\">管理员</a>", b.cfg.AdminIDs[0])
		}
	}
	up, down := b.engine.SidePrices(ctx, m)
	q := b.quickAmount()

	var sb strings.Builder
	fmt.Fprintf(&sb, "🎲 <b>BTC 涨跌竞猜 · %s</b>\n<i>%s</i>\n%s\n", b.roundTitle(m), roundSpan(m), divider)
	fmt.Fprintf(&sb, "💰 开盘价 <code>%s</code>\n", fmtUSD(m.OpenPrice))
	fmt.Fprintf(&sb, "⏰ <b>%s</b> 停止下注\n", b.engine.BetDeadline(m).Format("15:04:05"))
	fmt.Fprintf(&sb, "💹 盘口  涨 <b>%.2f</b> · 跌 <b>%.2f</b>\n", up, down)
	if m.CarryIn > 0 {
		fmt.Fprintf(&sb, "🎁 上期滚存 <b>+%s</b> 已注入奖池\n", fmtInt(m.CarryIn))
	}
	sb.WriteString(divider + "\n")
	fmt.Fprintf(&sb, "押涨 <code>/up %d</code>　押跌 <code>/down %d</code>\n", q, q)
	sb.WriteString("盘口 <code>/odds</code>　玩法 <code>/help</code>\n\n")
	fmt.Fprintf(&sb, "<i>%s</i>\n💳 充值 / 提现：%s", openSlogans[rand.Intn(len(openSlogans))], adminContact)
	caption := sb.String()
	kb := b.oddsKeyboard(false)

	if b.cfg.BannerPath != "" {
		if _, err := os.Stat(b.cfg.BannerPath); err == nil {
			if perr := b.tg.SendPhotoWithKeyboard(ctx, chatID, b.cfg.BannerPath, caption, kb); perr == nil {
				return
			} else {
				log.Printf("[bot] send photo fallback to text: %v", perr)
			}
		}
	}
	if serr := b.tg.SendMessageWithKeyboard(ctx, chatID, caption, kb); serr != nil {
		log.Printf("[bot] send open caption to %d: %v", chatID, serr)
	}
}

// NotifyMarketSettled 结算播报。区分四种情况：流局 / 无人下注 / 无人押中（滚存）/ 有赢家。
func (b *Bot) NotifyMarketSettled(chatID int64, m *models.Market, winners []models.Bet, totalPool, fee int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	title := b.roundTitle(m)
	var sb strings.Builder

	if m.Outcome == models.OutcomeNone {
		fmt.Fprintf(&sb, "⚪ <b>%s · 流局</b>\n行情获取失败，本期作废，所有注单已全额退款。", title)
		if m.CarryIn > 0 {
			fmt.Fprintf(&sb, "\n🎁 滚存奖金 <b>%s</b> 保留到下一期。", fmtInt(m.CarryIn))
		}
		b.send(ctx, chatID, sb.String())
		return
	}

	icon, result := "🔴", "跌/平"
	if m.Outcome == models.OutcomeUp {
		icon, result = "🟢", "涨"
	}
	fmt.Fprintf(&sb, "%s <b>%s 结算 · %s</b>\n", icon, title, result)
	fmt.Fprintf(&sb, "<code>%s → %s</code>  <b>%s</b>\n", fmtUSD(m.OpenPrice), fmtUSD(m.ClosePrice), signedUSD(m.ClosePrice-m.OpenPrice))
	sb.WriteString(divider + "\n")

	if m.RealStaked() == 0 {
		if m.CarryOut > 0 {
			fmt.Fprintf(&sb, "本期无人下注，滚存奖金 <b>%s</b> 继续留给下一期 🎁", fmtInt(m.CarryOut))
		} else {
			sb.WriteString("本期无人下注。")
		}
		b.send(ctx, chatID, sb.String())
		return
	}

	fmt.Fprintf(&sb, "💰 总注 <b>%s</b>（涨 %s · 跌 %s）\n", fmtInt(m.RealStaked()), fmtInt(m.TotalUp-m.Seed), fmtInt(m.TotalDown-m.Seed))
	var extras []string
	if m.CarryIn > 0 {
		extras = append(extras, "🎁 滚存 +"+fmtInt(m.CarryIn))
	}
	if m.Seed > 0 {
		extras = append(extras, "🏦 底仓 +"+fmtInt(2*m.Seed))
	}
	if fee > 0 {
		extras = append(extras, fmt.Sprintf("🏛 手续费 %s", fmtInt(fee)))
	}
	if len(extras) > 0 {
		sb.WriteString(strings.Join(extras, " · ") + "\n")
	}

	if len(winners) == 0 {
		fmt.Fprintf(&sb, "\n😵 <b>无人押中！</b>奖金 <b>%s</b> 滚存到下一期，越滚越大！", fmtInt(m.CarryOut))
		b.send(ctx, chatID, sb.String())
		return
	}

	fmt.Fprintf(&sb, "💵 奖池分配 <b>%s</b>\n\n🏆 <b>赢家 %d 人</b>（本金已保，按份数瓜分）\n", fmtInt(totalPool+m.CarryIn-fee), len(winners))
	sorted := append([]models.Bet(nil), winners...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Payout > sorted[j].Payout })
	const maxShown = 10
	medals := []string{"🥇", "🥈", "🥉"}
	for i, w := range sorted {
		if i == maxShown {
			fmt.Fprintf(&sb, "<i>…另有 %d 位赢家</i>\n", len(sorted)-maxShown)
			break
		}
		who := fmt.Sprintf("<code>%d</code>", w.UserID)
		if u, uerr := b.st.GetUser(ctx, w.UserID); uerr == nil {
			who = mention(u.ID, u.Username, u.DisplayName)
		}
		rank := "▫️"
		if i < len(medals) {
			rank = medals[i]
		}
		mult := float64(w.Payout) / float64(w.Amount)
		if w.Price > 0 {
			fmt.Fprintf(&sb, "%s %s  %s@%.2f → <b>%s</b> ×%.2f\n", rank, who, fmtInt(w.Amount), w.Price, fmtInt(w.Payout), mult)
		} else {
			fmt.Fprintf(&sb, "%s %s  %s → <b>%s</b> ×%.2f\n", rank, who, fmtInt(w.Amount), fmtInt(w.Payout), mult)
		}
	}
	b.send(ctx, chatID, strings.TrimRight(sb.String(), "\n"))
}

func (b *Bot) send(ctx context.Context, chatID int64, text string) {
	if err := b.tg.SendMessage(ctx, chatID, text); err != nil {
		log.Printf("[bot] send to %d: %v", chatID, err)
	}
}

// ---------- 工具 ----------

func (b *Bot) registerUser(ctx context.Context, from *telegram.User, chatID int64) {
	u := &models.User{ID: from.ID, Username: from.Username, DisplayName: from.FirstName}
	created, err := b.st.UpsertUser(ctx, u, b.cfg.SignupBonus)
	if err != nil {
		log.Printf("[bot] upsert user %d: %v", from.ID, err)
		return
	}
	if created && b.cfg.SignupBonus > 0 {
		log.Printf("[bot] new user %d (+%d bonus)", from.ID, b.cfg.SignupBonus)
	}
	if err := b.st.RecordUserChat(ctx, from.ID, chatID); err != nil {
		log.Printf("[bot] record user chat %d/%d: %v", from.ID, chatID, err)
	}
}

// splitCommand 解析命令。
// 支持：/up 100、/up100（连写金额）、/押涨 100、/押涨100、/market@任意机器人用户名。
func splitCommand(text string) (cmd string, args []string) {
	parts := strings.Fields(strings.TrimSpace(text))
	if len(parts) == 0 {
		return "", nil
	}
	token := parts[0]
	if i := strings.Index(token, "@"); i > 0 {
		token = token[:i]
	}
	token = strings.TrimPrefix(token, "/")
	if i := strings.IndexFunc(token, unicode.IsDigit); i > 0 {
		cmd = token[:i]
		return cmd, append([]string{token[i:]}, parts[1:]...)
	}
	return token, parts[1:]
}

// mention 生成 Telegram @提及文本（HTML 模式，展示名已转义）。
func mention(userID int64, username, name string) string {
	if username != "" {
		return "@" + html.EscapeString(username)
	}
	display := name
	if display == "" {
		display = strconv.FormatInt(userID, 10)
	}
	return fmt.Sprintf("<a href=\"tg://user?id=%d\">%s</a>", userID, html.EscapeString(display))
}
