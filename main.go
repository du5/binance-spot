package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"binance-spot/config"
	"binance-spot/spot"
	"binance-spot/store"
	"binance-spot/web"

	_ "github.com/joho/godotenv/autoload"
	"github.com/robfig/cron/v3"
)

func main() {
	configPath := flag.String("config", "config/config.json", "配置文件路径")
	once := flag.Bool("once", false, "立即执行一次再平衡后退出")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	recordStore, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("打开再平衡数据库失败: %v", err)
	}
	defer recordStore.Close()
	log.Printf("再平衡记录数据库: %s", cfg.DBPath)

	client, err := spot.NewSpotClient()
	if err != nil {
		log.Fatalf("创建币安客户端失败: %v", err)
	}
	client.SetRecorder(recordStore)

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

	if cfg.DeviationThreshold > 0 {
		go monitorDeviation(ctx, client, cfg, opts)
	}

	webServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           web.New(recordStore).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Printf("Web 看板已启动: http://%s", displayAddr(cfg.ListenAddr))
		if err := webServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Web 服务启动失败: %v", err)
		}
	}()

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

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := webServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("关闭 Web 服务失败: %v", err)
	}
}

// monitorDeviation 定期检查配置资产相对目标权重的最大偏离, 超过阈值时触发一次全组合再平衡。
func monitorDeviation(ctx context.Context, client *spot.Spot, cfg *config.Config, opts spot.RebalanceOptions) {
	interval, err := time.ParseDuration(cfg.DeviationCheckInterval)
	if err != nil {
		log.Printf("偏离检查间隔无效, 阈值再平衡未启动: %v", err)
		return
	}
	log.Printf("阈值再平衡已启用: 最大偏离 > %.2f%% 时触发全组合再平衡, 检查间隔 %s", cfg.DeviationThreshold, interval)

	armed := true
	check := func() {
		maxDeviation, err := client.MaxDeviation(ctx, cfg.Ratios)
		if err != nil {
			log.Printf("检查资产偏离失败: %v", err)
			return
		}
		if maxDeviation <= cfg.DeviationThreshold {
			if !armed {
				log.Printf("资产最大偏离回落至 %.2f%% (阈值 %.2f%%), 阈值再平衡重新启用", maxDeviation, cfg.DeviationThreshold)
			}
			armed = true
			return
		}
		if !armed {
			return
		}
		log.Printf("资产最大偏离 %.2f%% 超过阈值 %.2f%%, 触发全组合再平衡", maxDeviation, cfg.DeviationThreshold)
		if err := client.Rebalance(ctx, cfg.Ratios, opts); err != nil {
			log.Printf("阈值再平衡失败, 下个检查周期重试: %v", err)
			return
		}
		armed = false
	}

	check()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check()
		}
	}
}

func displayAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "localhost" + addr
	}
	return addr
}
