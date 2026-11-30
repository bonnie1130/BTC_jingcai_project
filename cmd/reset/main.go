// 统计重置工具：清空全部市场与下注记录、滚存归零，用户余额保留。
// 用法（先停掉 btcupdown.exe）：
//
//	go run ./cmd/reset -yes
package main

import (
	"flag"
	"fmt"
	"log"

	"btcupdown/internal/config"
	"btcupdown/internal/models"
	"btcupdown/internal/store"
)

func main() {
	yes := flag.Bool("yes", false, "确认执行清空（必须显式传 -yes）")
	flag.Parse()
	if !*yes {
		log.Fatal("用法: go run ./cmd/reset -yes  （清空市场/注单/滚存，保留用户余额）")
	}

	cfg, err := config.Load("config.yaml")
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	st, err := store.Open(cfg.Database.DSN)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()
	db := st.DB()

	// 清空注单（玩家统计：注次/注金/盈亏均由注单聚合，自动归零）
	resBets := db.Where("1=1").Delete(&models.Bet{})
	if resBets.Error != nil {
		log.Fatalf("清空注单失败: %v", resBets.Error)
	}
	// 清空全部市场（含进行中的一期，下一期自动开盘开始全新统计）
	resMarkets := db.Where("1=1").Delete(&models.Market{})
	if resMarkets.Error != nil {
		log.Fatalf("清空市场失败: %v", resMarkets.Error)
	}
	// 滚存余额归零
	if err := db.Model(&models.ChatSetting{}).Where("1=1").
		Update("carry_over", 0).Error; err != nil {
		log.Fatalf("滚存归零失败: %v", err)
	}

	fmt.Printf("✅ 重置完成：清空注单 %d 笔、市场 %d 期，滚存已归零；用户余额保留，下一期自动开盘后全新统计\n",
		resBets.RowsAffected, resMarkets.RowsAffected)
}
