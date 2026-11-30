// 手动群迁移工具：群升级为超级群后，把旧 chat id 的关联数据迁移到新 id。
// 用法（先停掉 btcupdown.exe）：
//
//	go run ./cmd/migratechat -from <旧chatID> -to <新chatID>
package main

import (
	"context"
	"flag"
	"fmt"
	"log"

	"btcupdown/internal/config"
	"btcupdown/internal/store"
)

func main() {
	var from, to int64
	flag.Int64Var(&from, "from", 0, "旧 chat id")
	flag.Int64Var(&to, "to", 0, "新 chat id（超级群）")
	flag.Parse()
	if from == 0 || to == 0 || from == to {
		log.Fatalf("用法: go run ./cmd/migratechat -from <旧chatID> -to <新chatID>")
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

	if err := st.MigrateChat(context.Background(), from, to); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	fmt.Printf("迁移完成：%d → %d（自动开盘设置 / 进行中市场 / 用户关联）\n", from, to)
}
