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
	"binance-spot/live"
	"binance-spot/spot"
	"binance-spot/store"
	"binance-spot/sweep"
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

	sweepCfg, err := sweep.LoadConfigFromEnv()
	if errors.Is(err, sweep.ErrNotConfigured) {
		log.Printf("BSC sweep 未配置, 跳过监听")
	} else if err != nil {
		log.Fatalf("BSC sweep 配置错误: %v", err)
	} else {
		go func() {
			if err := sweep.Run(ctx, sweepCfg); err != nil && ctx.Err() == nil {
				log.Printf("BSC sweep 监听退出: %v", err)
			}
		}()
	}

	readOnlyClient, err := spot.NewReadOnlySpotClient()
	if err != nil {
		log.Fatalf("创建看板只读客户端失败: %v", err)
	}
	liveService := live.New(readOnlyClient, cfg.Ratios)
	liveService.SetCandleWriter(recordStore)
	liveService.Start(ctx)

	rootMux := http.NewServeMux()
	rootMux.Handle("/", web.New(recordStore).Handler())
	rootMux.HandleFunc("/ws", liveService.ServeWS)

	webHandler := readOnlyHTTP(rootMux)
	webUser := strings.TrimSpace(os.Getenv("WEB_USERNAME"))
	webPass := os.Getenv("WEB_PASSWORD")
	switch {
	case webUser == "" && webPass == "":
		log.Printf("Web 看板未启用访问认证, 建议设置 WEB_USERNAME/WEB_PASSWORD, 或把 listen_addr 改为 127.0.0.1")
	case webUser == "" || webPass == "":
		log.Fatalf("WEB_USERNAME 和 WEB_PASSWORD 必须同时设置")
	default:
		webHandler = web.BasicAuth(webHandler, webUser, webPass)
		log.Printf("Web 看板已启用 Basic Auth (用户: %s)", webUser)
	}

	webServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webHandler,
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

// readOnlyHTTP 在 HTTP 层强制只读: 仅允许 GET/HEAD, 拒绝所有写入类请求。
func readOnlyHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func displayAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "localhost" + addr
	}
	return addr
}
