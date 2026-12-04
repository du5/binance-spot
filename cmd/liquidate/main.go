package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"binance-spot/config"
	"binance-spot/spot"

	_ "github.com/joho/godotenv/autoload"
)

func main() {
	configPath := flag.String("config", "config/config.json", "配置文件路径")
	dryRun := flag.Bool("dry-run", false, "只打印将要卖出的资产, 不提交订单")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	client, err := spot.NewSpotClient()
	if err != nil {
		log.Fatalf("创建币安客户端失败: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := client.TestConnection(ctx); err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	if *dryRun {
		log.Printf("dry-run 模式: 只预览, 不会下单")
	}
	opts := spot.RebalanceOptions{MaxSlippage: cfg.MaxSlippage, DepthLimit: cfg.DepthLimit}
	if err := client.LiquidateAll(ctx, opts, *dryRun); err != nil {
		log.Fatalf("清仓失败: %v", err)
	}
}
