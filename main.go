package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"binance-spot/config"
	"binance-spot/spot"

	_ "github.com/joho/godotenv/autoload"
	"github.com/robfig/cron/v3"
)

func main() {
	configPath := flag.String("config", "config.json", "配置文件路径")
	once := flag.Bool("once", false, "立即执行一次再平衡后退出")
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

	opts := spot.RebalanceOptions{MaxSlippage: cfg.MaxSlippage, DepthLimit: cfg.DepthLimit}
	if *once {
		if err := client.Rebalance(ctx, cfg.Ratios, opts); err != nil {
			log.Fatalf("再平衡失败: %v", err)
		}
		return
	}

	rebalanceCron := cron.New(
		cron.WithLocation(time.UTC),
		cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger)),
	)
	if _, err := rebalanceCron.AddFunc(cfg.Schedule, func() {
		log.Printf("开始执行再平衡")
		if err := client.Rebalance(context.Background(), cfg.Ratios, opts); err != nil {
			log.Printf("再平衡失败: %v", err)
		}
	}); err != nil {
		log.Fatalf("无效的 cron 表达式 %q: %v", cfg.Schedule, err)
	}
	rebalanceCron.Start()
	defer rebalanceCron.Stop()

	log.Printf("再平衡已调度: %s (UTC)", cfg.Schedule)
	for _, entry := range rebalanceCron.Entries() {
		log.Printf("下次执行时间(UTC): %s", entry.Next.UTC().Format(time.RFC3339))
	}

	<-ctx.Done()
	log.Printf("收到退出信号, 停止调度")
}
