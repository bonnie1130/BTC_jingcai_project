package models

import "time"

// ---------- 用户 ----------

type User struct {
	ID          int64  `gorm:"primaryKey"` // Telegram user id
	Username    string `gorm:"index"`
	DisplayName string
	Balance     int64      `gorm:"notNull;default:0"` // 积分余额
	LastDailyAt *time.Time // 最近一次签到时间
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ---------- 市场 ----------

type MarketStatus string

const (
	MarketStatusOpen     MarketStatus = "open"     // 下注中
	MarketStatusClosed   MarketStatus = "closed"   // 停止下注，等待结算
	MarketStatusSettled  MarketStatus = "settled"  // 已结算（含流局：outcome 为空）
	MarketStatusCanceled MarketStatus = "canceled" // 保留，当前流局也记为 settled + outcome 空
)

type Outcome string

const (
	OutcomeUp   Outcome = "up"   // 收盘价 > 开盘价
	OutcomeDown Outcome = "down" // 收盘价 <= 开盘价
	OutcomeNone Outcome = ""     // 未结算 / 流局
)

type Market struct {
	ID         uint         `gorm:"primaryKey"`
	ChatID     int64        `gorm:"index;notNull"` // Telegram 群 chat id
	CreatorID  int64        // 发起人（0 = 系统自动开盘）
	Asset      string       `gorm:"default:BTCUSDT"`
	OpenPrice  float64      // 开盘价（市场开启时快照）
	ClosePrice float64      // 收盘价（收盘时刻的 1 秒 K 线收盘价）
	OpenAt     time.Time    `gorm:"index"`
	CloseAt    time.Time    `gorm:"index"` // 截止/结算时间
	Status     MarketStatus `gorm:"index;default:open"`
	Outcome    Outcome      // 最终结果
	TotalUp    int64        // 看涨总注额（含开盘底仓）
	TotalDown  int64        // 看跌总注额（含开盘底仓）
	Seed       int64        // 开盘底仓（每边注入的初始压金，平台资金）
	CarryIn    int64        // 上期滚存进来的奖池
	Fee        int64        `gorm:"notNull;default:0"`     // 结算时实际抽取的平台手续费
	CarryOut   int64        `gorm:"notNull;default:0"`     // 结算时滚出到下一期的金额（无人押中 / 流局退回滚存）
	Booked     bool         `gorm:"notNull;default:false"` // 是否按新账务口径结算（true 时 Fee/CarryOut 可信；旧数据为 false）
	SettledAt  *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// RealStaked 本期用户真实注金（不含平台底仓）。
func (m *Market) RealStaked() int64 { return m.TotalUp + m.TotalDown - 2*m.Seed }

// ---------- 群设置 ----------

type ChatSetting struct {
	ChatID      int64 `gorm:"primaryKey"`    // Telegram 群 chat id
	AutoEnabled bool  `gorm:"default:false"` // 是否自动开盘
	CarryOver   int64 `gorm:"default:0"`     // 待滚存到下一期的奖池余额（无人押中累积）
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ---------- 用户-群关联（播报用：知道某用户活跃在哪些群） ----------

type UserChat struct {
	UserID    int64 `gorm:"primaryKey"`
	ChatID    int64 `gorm:"primaryKey"` // 群为负数，私聊为用户 id
	CreatedAt time.Time
}

// ---------- 下注 ----------

type BetSide string

const (
	BetSideUp   BetSide = "up"
	BetSideDown BetSide = "down"
)

// Valid 是否为合法方向。
func (s BetSide) Valid() bool { return s == BetSideUp || s == BetSideDown }

type BetStatus string

const (
	BetStatusActive BetStatus = "active" // 进行中
	BetStatusWon    BetStatus = "won"
	BetStatusLost   BetStatus = "lost"
	BetStatusRefund BetStatus = "refunded" // 市场流局
)

type Bet struct {
	ID        uint      `gorm:"primaryKey"`
	MarketID  uint      `gorm:"index;notNull"`
	UserID    int64     `gorm:"index;notNull"`
	Side      BetSide   `gorm:"notNull"`
	Amount    int64     `gorm:"notNull"` // 注额（积分）
	Price     float64   // 下单时锁定的盘口价（0 = 旧数据）
	Shares    float64   // 买入份数 = Amount / Price，决定赢家之间如何分剩余奖金
	Payout    int64     // 结算后的返还额（含本金），输为 0
	Status    BetStatus `gorm:"index;default:active"`
	CreatedAt time.Time
}

// ---------- 资金流水 ----------
// 记录下注/赔付之外的余额变动：注册、签到、充值、提现、后台调整。
// 下注与赔付本身记录在 bets 表，这里不重复记录。

type TxType string

const (
	TxTypeSignupBonus TxType = "signup_bonus" // 注册赠送
	TxTypeDailyBonus  TxType = "daily_bonus"  // 每日签到
	TxTypeDeposit     TxType = "deposit"      // 管理员充值（Bot 私聊 /deposit）
	TxTypeWithdraw    TxType = "withdraw"     // 管理员提现（Bot 私聊 /withdraw）
	TxTypeAdminAdjust TxType = "admin_adjust" // 后台手动调整余额
)

type Transaction struct {
	ID           uint      `gorm:"primaryKey"`
	UserID       int64     `gorm:"index"`
	MarketID     uint      `gorm:"index"`
	Type         TxType    `gorm:"index"`
	Amount       int64     // 正数入账 / 负数出账
	BalanceAfter int64     // 变动后余额
	OperatorID   int64     // 操作人 telegram id（后台 / 系统发放为 0）
	Note         string    // 备注
	CreatedAt    time.Time `gorm:"index"`
}
