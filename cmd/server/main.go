package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/gin-gonic/gin"

	"btcupdown/internal/bot"
	"btcupdown/internal/config"
	"btcupdown/internal/market"
	"btcupdown/internal/price"
	"btcupdown/internal/server"
	"btcupdown/internal/store"
	"btcupdown/internal/telegram"
)

func main() {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // Ctrl+C 优雅退出
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		cancel()
	}()

	// 1. 存储
	st, err := store.Open(cfg.Database.DSN)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	// 2. 行情源（TODO: 多源聚合 + 价格偏离校验，作为去中心化预言机雏形）
	feed := price.NewBinance()

	// 3. Bot + 引擎（互为依赖：引擎通知走 Bot，Bot 下注走引擎）
	tg := telegram.NewClient(cfg.BotToken)
	b := bot.New(cfg, tg, st, nil, feed)
	engine := market.NewEngine(cfg, st, feed, b)
	b.SetEngine(engine)

	// 4. 结算引擎循环 + 自动开盘循环
	go engine.Run(ctx)
	go engine.RunAuto(ctx)

	// 5. 清除命令菜单：群聊里点选菜单命令时 Telegram 客户端会自动追加
	//    "@机器人用户名" 后缀（/market@xxx），用户普遍反感。
	//    清空注册后输入 "/" 不再弹菜单，直接手敲纯命令即可；命令说明都在 /help 里。
	//    （若以后想恢复菜单，把空列表换回命令列表即可。）
	if err := tg.SetCommands(ctx, []telegram.BotCommand{}); err != nil {
		log.Printf("clear commands: %v", err)
	}

	// 6. 接入 Telegram + HTTP 服务（含管理后台）
	gin.SetMode(gin.ReleaseMode)
	r := server.NewRouter(cfg, b, st, feed, engine)
	switch cfg.Mode {
	case "polling":
		log.Printf("telegram polling 模式启动")
		go tg.PollLoop(ctx, b.HandleUpdate)
		go func() {
			log.Printf("管理后台: http://%s/admin/", cfg.HTTPListen)
			if err := r.Run(cfg.HTTPListen); err != nil {
				log.Printf("http server exit: %v", err)
			}
		}()
		<-ctx.Done()
	case "webhook":
		if err := tg.SetWebhook(ctx, cfg.Webhook.PublicURL+"/webhook/telegram", cfg.Webhook.Secret); err != nil {
			log.Fatalf("set webhook: %v", err)
		}
		log.Printf("webhook 模式监听 %s", cfg.Webhook.Listen)
		if err := r.Run(cfg.Webhook.Listen); err != nil {
			log.Fatalf("http server: %v", err)
		}
	default:
		log.Fatalf("未知 mode: %s", cfg.Mode)
	}
	log.Println("bye")
}
