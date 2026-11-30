// 数据库诊断工具：查看市场、注单、用户余额概况。
// 用法：go run ./cmd/dbcheck
package main

import (
	"fmt"
	"log"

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
	db := st.DB()

	var markets []models.Market
	if err := db.Order("id").Find(&markets).Error; err != nil {
		log.Fatalf("query markets: %v", err)
	}
	fmt.Printf("=== 市场（共 %d 个）===\n", len(markets))
	for _, m := range markets {
		var nBets int64
		db.Model(&models.Bet{}).Where("market_id = ?", m.ID).Count(&nBets)
		fmt.Printf("#%-3d chat=%-12d status=%-8s outcome=%-4s 池(up=%d/down=%d) 注单=%d 开盘=%.2f 收盘=%.2f\n",
			m.ID, m.ChatID, m.Status, m.Outcome, m.TotalUp, m.TotalDown, nBets, m.OpenPrice, m.ClosePrice)
	}

	var bets []models.Bet
	if err := db.Order("id").Find(&bets).Error; err != nil {
		log.Fatalf("query bets: %v", err)
	}
	fmt.Printf("\n=== 注单（共 %d 笔）===\n", len(bets))
	for _, bet := range bets {
		fmt.Printf("#%-4d market=%-3d user=%-12d side=%-4s 押%-6d 价%.2f 份%.1f → status=%-7s payout=%d\n",
			bet.ID, bet.MarketID, bet.UserID, bet.Side, bet.Amount, bet.Price, bet.Shares, bet.Status, bet.Payout)
	}

	var users []models.User
	if err := db.Order("balance DESC").Find(&users).Error; err != nil {
		log.Fatalf("query users: %v", err)
	}
	fmt.Printf("\n=== 用户（共 %d 个）===\n", len(users))
	for _, u := range users {
		fmt.Printf("%-12d %s 余额=%d\n", u.ID, u.DisplayName, u.Balance)
	}
}
