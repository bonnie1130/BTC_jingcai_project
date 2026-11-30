// 一次性数据修复工具：补发历史上因结算 bug 未到账的奖金。
//
// 背景：旧版结算时赢家赔付写在了临时副本上，导致注单库中赢家
// 一直停留在 active 状态、赔付为 0、账户从未入账。
// 本工具扫描所有已结算市场，找到卡在 active 的注单，按当时的
// 规则（锁定价份额 / 旧版总池分账）重算赔付并补入账。
//
// 用法：先停掉 btcupdown.exe，然后运行 go run ./cmd/repair
package main

import (
	"context"
	"fmt"
	"log"
	"math"

	"btcupdown/internal/config"
	"btcupdown/internal/models"
	"btcupdown/internal/store"
)

func main() {
	cfg, err := config.Load("config.yaml")
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	st, err := store.Open(cfg.Database.DSN)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	ctx := context.Background()
	db := st.DB()

	var markets []models.Market
	if err := db.Where("status = ?", models.MarketStatusSettled).Find(&markets).Error; err != nil {
		log.Fatalf("query markets: %v", err)
	}

	fixedBets, totalCredited := 0, int64(0)
	for _, m := range markets {
		var bets []models.Bet
		if err := db.Where("market_id = ? AND status = ?", m.ID, models.BetStatusActive).
			Find(&bets).Error; err != nil {
			log.Fatalf("query bets: %v", err)
		}
		if len(bets) == 0 {
			continue
		}
		log.Printf("市场 #%d（outcome=%s）有 %d 笔卡住的注单，开始修复", m.ID, m.Outcome, len(bets))

		totalPool := m.TotalUp + m.TotalDown
		// 旧注单（无锁定价）的赢家总注额，用于总池分账兜底
		var legacyWinStake int64
		if m.Outcome != models.OutcomeNone {
			for _, bet := range bets {
				if winner(bet, m.Outcome) && bet.Shares <= 0 {
					legacyWinStake += bet.Amount
				}
			}
		}

		for _, bet := range bets {
			var (
				status models.BetStatus
				payout int64
			)
			switch {
			case m.Outcome == models.OutcomeNone:
				// 流局：退款
				status, payout = models.BetStatusRefund, bet.Amount
			case winner(bet, m.Outcome):
				status = models.BetStatusWon
				switch {
				case bet.Shares > 0:
					payout = int64(math.Round(bet.Shares))
				case legacyWinStake > 0:
					payout = totalPool * bet.Amount / legacyWinStake
				default:
					payout = bet.Amount
				}
			default:
				status, payout = models.BetStatusLost, 0
			}

			if err := db.Model(&models.Bet{}).Where("id = ?", bet.ID).
				Updates(map[string]any{"status": status, "payout": payout}).Error; err != nil {
				log.Fatalf("update bet %d: %v", bet.ID, err)
			}
			if payout > 0 {
				if err := st.AddBalance(ctx, bet.UserID, payout); err != nil {
					log.Fatalf("credit user %d: %v", bet.UserID, err)
				}
				totalCredited += payout
			}
			fixedBets++
			log.Printf("  注单#%d 用户=%d 押%d → status=%s payout=%d",
				bet.ID, bet.UserID, bet.Amount, status, payout)
		}
	}
	fmt.Printf("\n修复完成：共修复 %d 笔注单，补发 %d 积分\n", fixedBets, totalCredited)
}

func winner(b models.Bet, o models.Outcome) bool {
	return (b.Side == models.BetSideUp && o == models.OutcomeUp) ||
		(b.Side == models.BetSideDown && o == models.OutcomeDown)
}
