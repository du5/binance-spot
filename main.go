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
	coordinator := newTradeCoordinator(client, cfg, opts, webApp)
	allocationCron := startAllocationMonitor(ctx, coordinator, cfg)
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
		log.Printf("开始执行月度再平衡")
		coordinator.monthlyRebalance(context.Background())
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

// rebalanceDedupWindow 用于抑制月度再平衡和每日偏离检查在 2 号 00:00 同时触发时的重复交易。
const rebalanceDedupWindow = 10 * time.Minute

// tradeCoordinator 串行化月度再平衡与每日偏离检查, 并负责把资产配置快照推送到 Web 看板。
type tradeCoordinator struct {
	client          *spot.Spot
	cfg             *config.Config
	opts            spot.RebalanceOptions
	publisher       *web.Server
	monthlySchedule cron.Schedule
	mu              sync.Mutex
	armed           bool
	lastRebalance   time.Time
}

func newTradeCoordinator(client *spot.Spot, cfg *config.Config, opts spot.RebalanceOptions, publisher *web.Server) *tradeCoordinator {
	monthlySchedule, err := cron.ParseStandard(cfg.Schedule)
	if err != nil {
		log.Fatalf("无效的月度再平衡 cron 表达式 %q: %v", cfg.Schedule, err)
	}
	return &tradeCoordinator{
		client:          client,
		cfg:             cfg,
		opts:            opts,
		publisher:       publisher,
		monthlySchedule: monthlySchedule,
		armed:           true,
	}
}

// publishAllocation 生成并推送最新配置快照; 调用方需持有 c.mu。
func (c *tradeCoordinator) publishAllocation(ctx context.Context) *spot.Allocation {
	allocation, err := c.client.ComputeAllocation(ctx, c.cfg.Ratios, c.cfg.DeviationThreshold)
	if err != nil {
		log.Printf("检查资产配置失败: %v", err)
		return nil
	}
	allocation.CheckSchedule = c.cfg.DeviationCheckSchedule
	c.publisher.SetAllocation(allocation)
	return allocation
}

// check 执行一次持仓检查; allowRebalance 为 false 时只刷新看板, 不触发交易。
func (c *tradeCoordinator) check(ctx context.Context, allowRebalance bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	allocation := c.publishAllocation(ctx)
	if allocation == nil || !allowRebalance {
		return
	}
	// 当前分钟同时命中月度再平衡 schedule 时, 优先执行月度再平衡,
	// 而不是走阈值触发逻辑, 保证两个定时同一分钟触发时由 schedule 主导。
	if c.monthlyDue(time.Now()) {
		log.Printf("检测到月度再平衡计划已到期, 优先执行月度再平衡")
		c.runMonthlyLocked(ctx)
		return
	}
	if c.cfg.DeviationThreshold <= 0 {
		return
	}
	if allocation.MaxDeviation <= c.cfg.DeviationThreshold {
		if !c.armed {
			log.Printf("资产最大偏离回落至 %.2f%% (阈值 %.2f%%), 阈值再平衡重新启用", allocation.MaxDeviation, c.cfg.DeviationThreshold)
		}
		c.armed = true
		return
	}
	if !c.armed || c.recentlyRebalanced() {
		return
	}

	log.Printf("资产最大偏离 %.2f%% 超过阈值 %.2f%%, 触发全组合再平衡", allocation.MaxDeviation, c.cfg.DeviationThreshold)
	if err := c.client.Rebalance(ctx, c.cfg.Ratios, c.opts); err != nil {
		log.Printf("阈值再平衡失败, 下个检查周期重试: %v", err)
		return
	}
	c.armed = false
	c.lastRebalance = time.Now()
	c.publishAllocation(ctx)
}

// monthlyRebalance 执行月度再平衡; 若刚刚已经再平衡过则跳过, 避免与每日检查重复交易。
func (c *tradeCoordinator) monthlyRebalance(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runMonthlyLocked(ctx)
}

// runMonthlyLocked 是月度再平衡的实际执行体; 调用方需持有 c.mu。
func (c *tradeCoordinator) runMonthlyLocked(ctx context.Context) {
	if c.recentlyRebalanced() {
		log.Printf("最近 %s 内已完成再平衡, 跳过本次月度再平衡", rebalanceDedupWindow)
		return
	}
	if err := c.client.Rebalance(ctx, c.cfg.Ratios, c.opts); err != nil {
		log.Printf("月度再平衡失败: %v", err)
		return
	}
	c.armed = false
	c.lastRebalance = time.Now()
	c.publishAllocation(ctx)
}

func (c *tradeCoordinator) recentlyRebalanced() bool {
	return !c.lastRebalance.IsZero() && time.Since(c.lastRebalance) < rebalanceDedupWindow
}

// monthlyDue 判断当前分钟是否命中月度再平衡 cron (UTC)。
func (c *tradeCoordinator) monthlyDue(now time.Time) bool {
	minute := now.UTC().Truncate(time.Minute)
	return c.monthlySchedule.Next(minute.Add(-time.Minute)).Equal(minute)
}

// startAllocationMonitor 启动每日检查 cron, 并做一次只读初始检查让看板立即有数据。
func startAllocationMonitor(ctx context.Context, coordinator *tradeCoordinator, cfg *config.Config) *cron.Cron {
	log.Printf("资产配置监控已启动: 检查计划 %s (UTC), 偏离阈值 %.2f%%", cfg.DeviationCheckSchedule, cfg.DeviationThreshold)

	scheduler := cron.New(
		cron.WithLocation(time.UTC),
		cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger)),
	)
	if _, err := scheduler.AddFunc(cfg.DeviationCheckSchedule, func() { coordinator.check(ctx, true) }); err != nil {
		log.Fatalf("无效的偏离检查 cron 表达式 %q: %v", cfg.DeviationCheckSchedule, err)
	}
	scheduler.Start()
	go coordinator.check(ctx, false)
	return scheduler
}

func displayAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "localhost" + addr
	}
	return addr
}
