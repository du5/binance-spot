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
	"sync"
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

	webApp := web.New(recordStore)
	allocationCron := startAllocationMonitor(ctx, client, cfg, opts, webApp)
	defer allocationCron.Stop()

	webServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webApp.Handler(),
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

// startAllocationMonitor 按 cron (UTC) 生成资产配置快照并推送到 Web 看板;
// 最大偏离超过阈值时触发一次全组合再平衡。启动时先做一次只读检查, 避免重启即交易,
// 同时让看板在首个计划时间点之前也有数据。
func startAllocationMonitor(ctx context.Context, client *spot.Spot, cfg *config.Config, opts spot.RebalanceOptions, publisher *web.Server) *cron.Cron {
	log.Printf("资产配置监控已启动: 检查计划 %s (UTC), 偏离阈值 %.2f%%", cfg.DeviationCheckSchedule, cfg.DeviationThreshold)

	var (
		checkMu sync.Mutex
		armed   = true
	)
	check := func(allowRebalance bool) {
		checkMu.Lock()
		defer checkMu.Unlock()

		allocation, err := client.ComputeAllocation(ctx, cfg.Ratios, cfg.DeviationThreshold)
		if err != nil {
			log.Printf("检查资产配置失败: %v", err)
			return
		}
		allocation.CheckSchedule = cfg.DeviationCheckSchedule
		publisher.SetAllocation(allocation)

		if !allowRebalance || cfg.DeviationThreshold <= 0 {
			return
		}
		if allocation.MaxDeviation <= cfg.DeviationThreshold {
			if !armed {
				log.Printf("资产最大偏离回落至 %.2f%% (阈值 %.2f%%), 阈值再平衡重新启用", allocation.MaxDeviation, cfg.DeviationThreshold)
			}
			armed = true
			return
		}
		if !armed {
			return
		}
		log.Printf("资产最大偏离 %.2f%% 超过阈值 %.2f%%, 触发全组合再平衡", allocation.MaxDeviation, cfg.DeviationThreshold)
		if err := client.Rebalance(ctx, cfg.Ratios, opts); err != nil {
			log.Printf("阈值再平衡失败, 下个检查周期重试: %v", err)
			return
		}
		armed = false
	}

	scheduler := cron.New(
		cron.WithLocation(time.UTC),
		cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger)),
	)
	if _, err := scheduler.AddFunc(cfg.DeviationCheckSchedule, func() { check(true) }); err != nil {
		log.Fatalf("无效的偏离检查 cron 表达式 %q: %v", cfg.DeviationCheckSchedule, err)
	}
	scheduler.Start()
	go check(false)
	return scheduler
}

func displayAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "localhost" + addr
	}
	return addr
}
