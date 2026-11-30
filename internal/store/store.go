// Package store 数据访问层（SQLite / GORM）。
//
// 资金相关的写操作都在单个事务里完成，保证"余额 / 奖池 / 注单 / 流水"四者一致：
//   - OpenMarket：检查本群无进行中市场 + 领取滚存 + 建市场
//   - PlaceBet：校验市场仍可下注 + 扣余额 + 累加盘口 + 写注单
//   - SettleMarket：防重复结算 + 注单定状态 + 赢家入账 + 滚存写回群设置
//   - AdjustBalance：改余额 + 写资金流水
package store

import (
	"context"
	"log"
	"strings"
	"time"

	"btcupdown/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Store 所有数据操作的入口。业务层只依赖此结构。
type Store struct {
	db *gorm.DB
}

func Open(dsn string) (*Store, error) {
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	// SQLite 单写者：串行化所有连接，避免 "database is locked" 以及并发事务之间的检查-写入竞态。
	// 注意：事务回调里只能用 tx，不能再用 s.db，否则会自锁。
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	if err := db.AutoMigrate(
		&models.User{},
		&models.Market{},
		&models.Bet{},
		&models.Transaction{},
		&models.ChatSetting{},
		&models.UserChat{},
	); err != nil {
		return nil, err
	}
	// 每个群同一时刻最多一个 open 市场（数据库层兜底）。历史脏数据导致建索引失败时只告警不阻断启动。
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_markets_one_open_per_chat
		ON markets(chat_id) WHERE status = 'open'`).Error; err != nil {
		log.Printf("[store] 创建唯一 open 市场索引失败（可能存在同群多个 open 市场的旧数据）: %v", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) DB() *gorm.DB { return s.db }

// Close 关闭底层数据库连接。
func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// ---------- 用户-群关联 ----------

// RecordUserChat 记录用户出现过的聊天（充值/提现播报时定位群）。
func (s *Store) RecordUserChat(ctx context.Context, userID, chatID int64) error {
	return s.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(&models.UserChat{UserID: userID, ChatID: chatID}).Error
}

// UserChats 用户出现过的所有聊天。
func (s *Store) UserChats(ctx context.Context, userID int64) ([]int64, error) {
	var ucs []models.UserChat
	err := s.db.WithContext(ctx).Where("user_id = ?", userID).Find(&ucs).Error
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(ucs))
	for _, uc := range ucs {
		ids = append(ids, uc.ChatID)
	}
	return ids, nil
}

// ---------- 群设置 ----------

// SetAutoEnabled 开/关某群的自动开盘（upsert）。
func (s *Store) SetAutoEnabled(ctx context.Context, chatID int64, enabled bool) error {
	return s.db.WithContext(ctx).Assign("auto_enabled", enabled).
		FirstOrCreate(&models.ChatSetting{}, models.ChatSetting{ChatID: chatID}).Error
}

// AutoChats 返回所有开启自动开盘的群。
func (s *Store) AutoChats(ctx context.Context) ([]int64, error) {
	var cs []models.ChatSetting
	err := s.db.WithContext(ctx).Where("auto_enabled = ?", true).Find(&cs).Error
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ChatID)
	}
	return ids, nil
}

// GetChatSetting 查询某群设置。
func (s *Store) GetChatSetting(ctx context.Context, chatID int64) (*models.ChatSetting, error) {
	var c models.ChatSetting
	err := s.db.WithContext(ctx).First(&c, chatID).Error
	return &c, err
}

// ChatSettings 全部群设置（后台群列表用）。
func (s *Store) ChatSettings(ctx context.Context) ([]models.ChatSetting, error) {
	var cs []models.ChatSetting
	err := s.db.WithContext(ctx).Order("chat_id").Find(&cs).Error
	return cs, err
}

// ---------- 用户 ----------

func (s *Store) GetUser(ctx context.Context, id int64) (*models.User, error) {
	var u models.User
	err := s.db.WithContext(ctx).First(&u, id).Error
	return &u, err
}

func (s *Store) CreateUser(ctx context.Context, u *models.User) error {
	return s.db.WithContext(ctx).Create(u).Error
}

// AddBalance 直接加余额，不记流水（仅供修复工具等内部场景；业务上请用 AdjustBalance）。
func (s *Store) AddBalance(ctx context.Context, userID int64, delta int64) error {
	return s.db.WithContext(ctx).Model(&models.User{}).
		Where("id = ?", userID).
		Update("balance", gorm.Expr("balance + ?", delta)).Error
}

// AdjustBalance 改余额并写资金流水（同一事务）。
// delta < 0 时余额不足返回 ErrInsufficientBalance；用户不存在返回 ErrNotFound。
func (s *Store) AdjustBalance(ctx context.Context, userID, delta int64, typ models.TxType, operatorID int64, note string) (*models.User, error) {
	var u models.User
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&models.User{}).Where("id = ?", userID)
		if delta < 0 {
			q = q.Where("balance >= ?", -delta)
		}
		res := q.Update("balance", gorm.Expr("balance + ?", delta))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if err := tx.First(&u, userID).Error; err != nil {
				return ErrNotFound
			}
			return ErrInsufficientBalance
		}
		if err := tx.First(&u, userID).Error; err != nil {
			return err
		}
		return tx.Create(&models.Transaction{
			UserID: userID, Type: typ, Amount: delta, BalanceAfter: u.Balance,
			OperatorID: operatorID, Note: note,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByUsername 按用户名查找（/deposit @xxx 用）。
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	var u models.User
	err := s.db.WithContext(ctx).
		Where("username = ?", strings.TrimPrefix(username, "@")).First(&u).Error
	return &u, err
}

// UpsertUser 用户首次交互时注册（幂等）。返回是否为新用户。新用户的注册奖励记入流水。
func (s *Store) UpsertUser(ctx context.Context, u *models.User, signupBonus int64) (bool, error) {
	created := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exist models.User
		if err := tx.First(&exist, u.ID).Error; err == nil {
			// 老用户：刷新展示名
			return tx.Model(&models.User{}).Where("id = ?", u.ID).
				Updates(map[string]any{"username": u.Username, "display_name": u.DisplayName}).Error
		}
		if signupBonus > 0 {
			u.Balance += signupBonus
		}
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		created = true
		if signupBonus > 0 {
			return tx.Create(&models.Transaction{
				UserID: u.ID, Type: models.TxTypeSignupBonus, Amount: signupBonus,
				BalanceAfter: u.Balance, Note: "注册赠送",
			}).Error
		}
		return nil
	})
	return created, err
}

// ClaimDaily 每日签到：当天未领则原子地发放 bonus 并记录流水，返回是否领取成功。
func (s *Store) ClaimDaily(ctx context.Context, userID int64, dayStart time.Time, amount int64) (bool, error) {
	ok := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.User{}).
			Where("id = ? AND (last_daily_at IS NULL OR last_daily_at < ?)", userID, dayStart).
			Updates(map[string]any{
				"last_daily_at": time.Now(),
				"balance":       gorm.Expr("balance + ?", amount),
			})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		var u models.User
		if err := tx.First(&u, userID).Error; err != nil {
			return err
		}
		ok = true
		return tx.Create(&models.Transaction{
			UserID: userID, Type: models.TxTypeDailyBonus, Amount: amount,
			BalanceAfter: u.Balance, Note: "每日签到",
		}).Error
	})
	return ok, err
}

// TopUsers 余额排行。
func (s *Store) TopUsers(ctx context.Context, n int) ([]models.User, error) {
	var us []models.User
	err := s.db.WithContext(ctx).Order("balance DESC").Limit(n).Find(&us).Error
	return us, err
}

// ---------- 群迁移 ----------

// MigrateChat 群升级为超级群后，把该群所有关联数据迁移到新 chat id：
// 群设置（合并自动开盘与滚存）、进行中的市场（新群已有 open 市场时旧群的作废）、用户-群关联。
func (s *Store) MigrateChat(ctx context.Context, oldID, newID int64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 群设置：新行可能已存在——先合并再删旧行
		var oldCS models.ChatSetting
		if err := tx.First(&oldCS, oldID).Error; err == nil {
			var newCS models.ChatSetting
			if err := tx.First(&newCS, newID).Error; err == nil {
				updates := map[string]any{"carry_over": gorm.Expr("carry_over + ?", oldCS.CarryOver)}
				if oldCS.AutoEnabled {
					updates["auto_enabled"] = true
				}
				if err := tx.Model(&models.ChatSetting{}).Where("chat_id = ?", newID).
					Updates(updates).Error; err != nil {
					return err
				}
				if err := tx.Delete(&models.ChatSetting{}, oldID).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Model(&models.ChatSetting{}).Where("chat_id = ?", oldID).
					Update("chat_id", newID).Error; err != nil {
					return err
				}
			}
		}
		// 2. 进行中的市场：新群没有 open 市场才搬过去；否则旧群的直接作废（幽灵市场，无真实注单）
		var newOpen int64
		if err := tx.Model(&models.Market{}).
			Where("chat_id = ? AND status = ?", newID, models.MarketStatusOpen).
			Count(&newOpen).Error; err != nil {
			return err
		}
		if newOpen == 0 {
			if err := tx.Model(&models.Market{}).
				Where("chat_id = ? AND status IN ?", oldID,
					[]models.MarketStatus{models.MarketStatusOpen, models.MarketStatusClosed}).
				Update("chat_id", newID).Error; err != nil {
				return err
			}
		} else {
			now := time.Now()
			if err := tx.Model(&models.Market{}).
				Where("chat_id = ? AND status = ?", oldID, models.MarketStatusOpen).
				Updates(map[string]any{
					"status":     models.MarketStatusSettled,
					"outcome":    models.OutcomeNone,
					"settled_at": now,
				}).Error; err != nil {
				return err
			}
		}
		// 3. 用户关联：先去掉与新行重复的，再整体搬到新 id
		if err := tx.Exec(`DELETE FROM user_chats WHERE chat_id = ? AND user_id IN
			(SELECT user_id FROM user_chats WHERE chat_id = ?)`, newID, oldID).Error; err != nil {
			return err
		}
		return tx.Model(&models.UserChat{}).Where("chat_id = ?", oldID).
			Update("chat_id", newID).Error
	})
}

// ---------- 滚存 ----------

// ClaimCarryOver 领取该群待滚存的奖池（原子清零，返回金额）。
func (s *Store) ClaimCarryOver(ctx context.Context, chatID int64) (int64, error) {
	var amt int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		amt, e = claimCarry(tx, chatID)
		return e
	})
	return amt, err
}

func claimCarry(tx *gorm.DB, chatID int64) (int64, error) {
	var cs models.ChatSetting
	if err := tx.First(&cs, chatID).Error; err != nil {
		return 0, nil // 无设置行 → 滚存为 0
	}
	if cs.CarryOver <= 0 {
		return 0, nil
	}
	return cs.CarryOver, tx.Model(&models.ChatSetting{}).Where("chat_id = ?", chatID).
		Update("carry_over", 0).Error
}

// AddCarryOver 把金额滚存到该群下一期。
func (s *Store) AddCarryOver(ctx context.Context, chatID int64, amount int64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return addCarry(tx, chatID, amount)
	})
}

func addCarry(tx *gorm.DB, chatID, amount int64) error {
	if amount <= 0 {
		return nil
	}
	var cs models.ChatSetting
	if err := tx.FirstOrCreate(&cs, models.ChatSetting{ChatID: chatID}).Error; err != nil {
		return err
	}
	return tx.Model(&models.ChatSetting{}).Where("chat_id = ?", chatID).
		Update("carry_over", gorm.Expr("carry_over + ?", amount)).Error
}

// ---------- 市场 ----------

func (s *Store) CreateMarket(ctx context.Context, m *models.Market) error {
	return s.db.WithContext(ctx).Create(m).Error
}

// OpenMarket 原子开盘：本群无 open 市场 → 领取滚存注入 m.CarryIn → 建市场。
// 已有 open 市场返回 ErrMarketExists（滚存不会被领走）。
func (s *Store) OpenMarket(ctx context.Context, m *models.Market) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&models.Market{}).
			Where("chat_id = ? AND status = ?", m.ChatID, models.MarketStatusOpen).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrMarketExists
		}
		carry, err := claimCarry(tx, m.ChatID)
		if err != nil {
			return err
		}
		m.CarryIn = carry
		return tx.Create(m).Error
	})
}

func (s *Store) GetOpenMarket(ctx context.Context, chatID int64) (*models.Market, error) {
	var m models.Market
	err := s.db.WithContext(ctx).
		Where("chat_id = ? AND status = ?", chatID, models.MarketStatusOpen).
		Order("id DESC").First(&m).Error
	return &m, err
}

// MarketsToSettle 到期待结算的市场：open 且已过收盘时间，或 closed（上次结算中途失败）。
func (s *Store) MarketsToSettle(ctx context.Context, now time.Time) ([]models.Market, error) {
	var ms []models.Market
	err := s.db.WithContext(ctx).
		Where("(status = ? AND close_at <= ?) OR status = ?",
			models.MarketStatusOpen, now, models.MarketStatusClosed).
		Find(&ms).Error
	return ms, err
}

// CloseMarket 封盘 CAS：open → closed。返回是否由本次调用完成封盘（false = 已被别人封/结算）。
func (s *Store) CloseMarket(ctx context.Context, id uint) (bool, error) {
	res := s.db.WithContext(ctx).Model(&models.Market{}).
		Where("id = ? AND status = ?", id, models.MarketStatusOpen).
		Update("status", models.MarketStatusClosed)
	return res.RowsAffected > 0, res.Error
}

func (s *Store) SaveMarket(ctx context.Context, m *models.Market) error {
	return s.db.WithContext(ctx).Save(m).Error
}

// ---------- 下注 ----------

// PlaceBet 下注：市场必须仍为 open 且 close_at 晚于 lockAt（= 现在 + 停止下注提前量），
// 否则返回 ErrMarketClosed；余额不足返回 ErrInsufficientBalance。全部在一个事务里。
func (s *Store) PlaceBet(ctx context.Context, bet *models.Bet, lockAt time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		col := "total_down"
		if bet.Side == models.BetSideUp {
			col = "total_up"
		}
		res := tx.Model(&models.Market{}).
			Where("id = ? AND status = ? AND close_at > ?", bet.MarketID, models.MarketStatusOpen, lockAt).
			Update(col, gorm.Expr(col+" + ?", bet.Amount))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrMarketClosed
		}
		res = tx.Model(&models.User{}).
			Where("id = ? AND balance >= ?", bet.UserID, bet.Amount).
			Update("balance", gorm.Expr("balance - ?", bet.Amount))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrInsufficientBalance
		}
		return tx.Create(bet).Error
	})
}

// SideShares 某市场两边进行中注单的份数合计（旧注单无锁定价时按 0.5 折算，即 注金×2）。
func (s *Store) SideShares(ctx context.Context, marketID uint) (up, down float64, err error) {
	var rows []struct {
		Side   models.BetSide
		Shares float64
	}
	err = s.db.WithContext(ctx).Model(&models.Bet{}).
		Select("side, COALESCE(SUM(CASE WHEN shares > 0 THEN shares ELSE amount * 2 END), 0) AS shares").
		Where("market_id = ? AND status = ?", marketID, models.BetStatusActive).
		Group("side").Scan(&rows).Error
	for _, r := range rows {
		if r.Side == models.BetSideUp {
			up = r.Shares
		} else if r.Side == models.BetSideDown {
			down = r.Shares
		}
	}
	return up, down, err
}

func (s *Store) MarketBets(ctx context.Context, marketID uint) ([]models.Bet, error) {
	var bets []models.Bet
	err := s.db.WithContext(ctx).Where("market_id = ?", marketID).Find(&bets).Error
	return bets, err
}

// SettleMarket 结算落库（单事务）：
//  1. 市场 closed → settled（CAS 防重复结算），写入结果、收盘价、手续费、滚出金额
//  2. 每笔注单写状态与返还额，返还额 > 0 的入账
//  3. m.CarryOut > 0 时累加到群的待滚存余额
func (s *Store) SettleMarket(ctx context.Context, m *models.Market, bets []models.Bet) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.Market{}).
			Where("id = ? AND status = ?", m.ID, models.MarketStatusClosed).
			Updates(map[string]any{
				"status":      models.MarketStatusSettled,
				"outcome":     m.Outcome,
				"close_price": m.ClosePrice,
				"settled_at":  m.SettledAt,
				"fee":         m.Fee,
				"carry_out":   m.CarryOut,
				"booked":      true,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrAlreadySettled
		}
		for i := range bets {
			b := &bets[i]
			res := tx.Model(&models.Bet{}).
				Where("id = ? AND status = ?", b.ID, models.BetStatusActive).
				Updates(map[string]any{"status": b.Status, "payout": b.Payout})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue // 已处理过的注单不重复入账
			}
			if b.Payout > 0 {
				if err := tx.Model(&models.User{}).
					Where("id = ?", b.UserID).
					Update("balance", gorm.Expr("balance + ?", b.Payout)).Error; err != nil {
					return err
				}
			}
		}
		return addCarry(tx, m.ChatID, m.CarryOut)
	})
}

// ---------- 后台：进行中市场 ----------

// LiveMarket 进行中（open / closed 待结算）的市场 + 注单统计。
type LiveMarket struct {
	models.Market
	BetCount int64
	Bettors  int64
}

func (s *Store) LiveMarkets(ctx context.Context) ([]LiveMarket, error) {
	var rows []LiveMarket
	err := s.db.WithContext(ctx).Table("markets").
		Select("markets.*, COUNT(bets.id) AS bet_count, COUNT(DISTINCT bets.user_id) AS bettors").
		Joins("LEFT JOIN bets ON bets.market_id = markets.id").
		Where("markets.status IN ?", []models.MarketStatus{models.MarketStatusOpen, models.MarketStatusClosed}).
		Group("markets.id").Order("markets.close_at").Scan(&rows).Error
	return rows, err
}

// ---------- 后台：报表 ----------

// SettledMarketStats 已结算市场列表（新→旧）+ 每期返还合计。
func (s *Store) SettledMarketStats(ctx context.Context, limit int) ([]models.Market, map[uint]int64, error) {
	var ms []models.Market
	err := s.db.WithContext(ctx).
		Where("status = ?", models.MarketStatusSettled).
		Order("id DESC").Limit(limit).Find(&ms).Error
	if err != nil {
		return nil, nil, err
	}
	payouts := make(map[uint]int64, len(ms))
	if len(ms) == 0 {
		return ms, payouts, nil
	}
	ids := make([]uint, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	var rows []struct {
		MarketID uint
		Total    int64
	}
	if err := s.db.WithContext(ctx).Model(&models.Bet{}).
		Select("market_id, SUM(payout) AS total").
		Where("market_id IN ?", ids).
		Group("market_id").Scan(&rows).Error; err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		payouts[r.MarketID] = r.Total
	}
	return ms, payouts, nil
}

// Totals 全局账务汇总（全部历史，不受报表行数限制）。
type Totals struct {
	SettledMarkets int64 // 已结算期数（含流局）
	VoidMarkets    int64 // 流局期数
	RealStaked     int64 // 累计用户真实注金
	Payouts        int64 // 累计返还（赢家赔付 + 流局退款）
	PlatformPL     int64 // 平台累计净收益（新口径：注金 + 滚入 − 返还 − 滚出；旧数据按手续费估算）
	FeeIncome      int64 // 累计手续费
	Users          int64 // 注册用户数
	UserBalances   int64 // 玩家余额合计（平台对玩家的负债）
	CarryPool      int64 // 各群待滚存奖池合计
	ActiveStakes   int64 // 进行中注单的注金合计
	ActiveBets     int64 // 进行中注单数
}

func (s *Store) Totals(ctx context.Context, feePercent int64) (*Totals, error) {
	db := s.db.WithContext(ctx)
	t := &Totals{}
	settled := models.MarketStatusSettled

	var m struct {
		N, Void, Staked int64
	}
	if err := db.Model(&models.Market{}).
		Select("COUNT(*) AS n, "+
			"COALESCE(SUM(CASE WHEN outcome = '' THEN 1 ELSE 0 END),0) AS void, "+
			"COALESCE(SUM(total_up + total_down - 2*seed),0) AS staked").
		Where("status = ?", settled).Scan(&m).Error; err != nil {
		return nil, err
	}
	t.SettledMarkets, t.VoidMarkets, t.RealStaked = m.N, m.Void, m.Staked

	// 新口径（booked）：平台收益 = 注金 + 滚入 − 返还 − 滚出（底仓亏损、取整误差都会如实体现）
	var bk struct{ Inflow, Fee int64 }
	if err := db.Model(&models.Market{}).
		Select("COALESCE(SUM(total_up + total_down - 2*seed + carry_in - carry_out),0) AS inflow, "+
			"COALESCE(SUM(fee),0) AS fee").
		Where("status = ? AND booked = ?", settled, true).Scan(&bk).Error; err != nil {
		return nil, err
	}
	var bkPay, allPay int64
	if err := db.Table("bets").Select("COALESCE(SUM(bets.payout),0)").
		Joins("JOIN markets ON markets.id = bets.market_id").
		Where("markets.status = ? AND markets.booked = ?", settled, true).Scan(&bkPay).Error; err != nil {
		return nil, err
	}
	if err := db.Table("bets").Select("COALESCE(SUM(bets.payout),0)").
		Joins("JOIN markets ON markets.id = bets.market_id").
		Where("markets.status = ?", settled).Scan(&allPay).Error; err != nil {
		return nil, err
	}
	// 旧数据（未记账）：按"非流局期的真实注金 × 手续费率"估算
	var legacyStaked int64
	if err := db.Model(&models.Market{}).
		Select("COALESCE(SUM(total_up + total_down - 2*seed),0)").
		Where("status = ? AND (booked IS NULL OR booked = ?) AND outcome <> ''", settled, false).Scan(&legacyStaked).Error; err != nil {
		return nil, err
	}
	legacyFee := legacyStaked * feePercent / 100
	t.Payouts = allPay
	t.PlatformPL = bk.Inflow - bkPay + legacyFee
	t.FeeIncome = bk.Fee + legacyFee

	if err := db.Model(&models.User{}).Count(&t.Users).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&models.User{}).Select("COALESCE(SUM(balance),0)").Scan(&t.UserBalances).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&models.ChatSetting{}).Select("COALESCE(SUM(carry_over),0)").Scan(&t.CarryPool).Error; err != nil {
		return nil, err
	}
	var ab struct{ N, Amt int64 }
	if err := db.Model(&models.Bet{}).Select("COUNT(*) AS n, COALESCE(SUM(amount),0) AS amt").
		Where("status = ?", models.BetStatusActive).Scan(&ab).Error; err != nil {
		return nil, err
	}
	t.ActiveBets, t.ActiveStakes = ab.N, ab.Amt
	return t, nil
}

// ---------- 后台：玩家 ----------

// UserRow 用户 + 下注统计（后台玩家列表用）。
type UserRow struct {
	models.User
	BetCount    int64 // 下注次数
	TotalStaked int64 // 累计注金
	TotalPayout int64 // 累计返还（含赢款与退款）
	WonCount    int64 // 赢的笔数
	LostCount   int64 // 输的笔数
	ActiveCount int64 // 进行中的笔数
	NetPL       int64 // 已结算净盈亏 = 返还 − 已结算注金（进行中的注单不计入）
}

const userStatsSelect = "users.*," +
	"COUNT(bets.id) AS bet_count," +
	"COALESCE(SUM(bets.amount), 0) AS total_staked," +
	"COALESCE(SUM(bets.payout), 0) AS total_payout," +
	"COALESCE(SUM(CASE WHEN bets.status = 'won' THEN 1 ELSE 0 END), 0) AS won_count," +
	"COALESCE(SUM(CASE WHEN bets.status = 'lost' THEN 1 ELSE 0 END), 0) AS lost_count," +
	"COALESCE(SUM(CASE WHEN bets.status = 'active' THEN 1 ELSE 0 END), 0) AS active_count," +
	"COALESCE(SUM(bets.payout), 0) - COALESCE(SUM(CASE WHEN bets.status <> 'active' THEN bets.amount ELSE 0 END), 0) AS net_pl"

// UsersWithStats 全部用户（含下注统计与盈亏），按余额降序。
func (s *Store) UsersWithStats(ctx context.Context) ([]UserRow, error) {
	var rows []UserRow
	err := s.db.WithContext(ctx).Table("users").
		Select(userStatsSelect).
		Joins("LEFT JOIN bets ON bets.user_id = users.id").
		Group("users.id").Order("users.balance DESC").Scan(&rows).Error
	return rows, err
}

// UserWithStats 单个用户的统计（玩家详情用）。
func (s *Store) UserWithStats(ctx context.Context, userID int64) (*UserRow, error) {
	var rows []UserRow
	err := s.db.WithContext(ctx).Table("users").
		Select(userStatsSelect).
		Joins("LEFT JOIN bets ON bets.user_id = users.id").
		Where("users.id = ?", userID).
		Group("users.id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return &rows[0], nil
}

// ---------- 后台：注单 ----------

// BetDetail 下注明细（联表用户名与所属市场）。
type BetDetail struct {
	models.Bet
	DisplayName  string
	Username     string
	ChatID       int64
	MarketOpenAt time.Time
}

func (s *Store) betDetailQuery(ctx context.Context) *gorm.DB {
	return s.db.WithContext(ctx).Table("bets").
		Select("bets.*, users.display_name, users.username, markets.chat_id, markets.open_at AS market_open_at").
		Joins("LEFT JOIN users ON users.id = bets.user_id").
		Joins("LEFT JOIN markets ON markets.id = bets.market_id")
}

// RecentBets 最近下注明细（新→旧），limit 条。
func (s *Store) RecentBets(ctx context.Context, limit int) ([]BetDetail, error) {
	var rows []BetDetail
	err := s.betDetailQuery(ctx).Order("bets.id DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}

// ActiveBets 全部进行中的注单（新→旧），不受最近 N 条限制。
func (s *Store) ActiveBets(ctx context.Context) ([]BetDetail, error) {
	var rows []BetDetail
	err := s.betDetailQuery(ctx).Where("bets.status = ?", models.BetStatusActive).
		Order("bets.id DESC").Scan(&rows).Error
	return rows, err
}

// UserBets 某个用户的下注明细（新→旧）。
func (s *Store) UserBets(ctx context.Context, userID int64, limit int) ([]BetDetail, error) {
	var rows []BetDetail
	err := s.betDetailQuery(ctx).Where("bets.user_id = ?", userID).
		Order("bets.id DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}

// ---------- 后台：资金流水 ----------

// TxDetail 流水 + 用户名。
type TxDetail struct {
	models.Transaction
	DisplayName string
	Username    string
}

// Transactions 资金流水（新→旧）。userID > 0 时只看该用户。
func (s *Store) Transactions(ctx context.Context, userID int64, limit int) ([]TxDetail, error) {
	var rows []TxDetail
	q := s.db.WithContext(ctx).Table("transactions").
		Select("transactions.*, users.display_name, users.username").
		Joins("LEFT JOIN users ON users.id = transactions.user_id")
	if userID > 0 {
		q = q.Where("transactions.user_id = ?", userID)
	}
	err := q.Order("transactions.id DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}
