package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	// DefaultSchedule 为 UTC 每月 2 号 00:00。
	DefaultSchedule = "0 0 2 * *"
	// DefaultDepthLimit 为查询订单薄时使用的档位数量。
	DefaultDepthLimit = 500
	// DefaultDBPath 是再平衡记录的 SQLite 数据库路径。
	DefaultDBPath = "rebalance.db"
	// DefaultListenAddr 是看板 HTTP 服务监听地址。
	DefaultListenAddr = ":8080"
	// DefaultDeviationCheckInterval 是阈值再平衡的默认检查间隔。
	DefaultDeviationCheckInterval = "1m"
	quoteAsset                    = "USDT"
)

// Config 为再平衡配置。
type Config struct {
	// Schedule 是 cron 表达式, 按 UTC 时区解释。
	Schedule string `json:"schedule"`
	// MaxSlippage 是允许的最大滑点比例, 例如 0.005 表示 0.5%。
	MaxSlippage float64 `json:"max_slippage"`
	// DepthLimit 是下单前查询订单薄的档位数量。
	DepthLimit int `json:"depth_limit"`
	// DBPath 是再平衡记录 SQLite 数据库的路径。
	DBPath string `json:"db_path"`
	// ListenAddr 是 Web 看板的监听地址, 例如 ":8080" 或 "127.0.0.1:8080"。
	ListenAddr string `json:"listen_addr"`
	// DeviationThreshold 是触发全组合再平衡的最大允许偏离（百分点），0 表示关闭该策略。
	DeviationThreshold float64 `json:"deviation_threshold"`
	// DeviationCheckInterval 是偏离检查间隔，Go duration 字符串，默认 "1m"。
	DeviationCheckInterval string `json:"deviation_check_interval"`
	// Ratios 是基础资产到目标权重的映射, 例如 {"BTC": 40, "ETH": 60}。
	Ratios map[string]float64 `json:"ratios"`
}

// Load 从指定路径读取配置并做启动校验。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件 %s 失败: %w", path, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件 %s 失败: %w", path, err)
	}

	if cfg.Schedule == "" {
		cfg.Schedule = DefaultSchedule
	}
	if cfg.MaxSlippage <= 0 || cfg.MaxSlippage >= 1 {
		return nil, fmt.Errorf("max_slippage 必须在 (0, 1) 之间, 当前为 %v", cfg.MaxSlippage)
	}
	if cfg.DepthLimit <= 0 {
		cfg.DepthLimit = DefaultDepthLimit
	}
	if cfg.DBPath == "" {
		cfg.DBPath = DefaultDBPath
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if cfg.DeviationThreshold < 0 || cfg.DeviationThreshold >= 100 {
		return nil, fmt.Errorf("deviation_threshold 必须在 [0, 100) 之间, 当前为 %v", cfg.DeviationThreshold)
	}
	if cfg.DeviationCheckInterval == "" {
		cfg.DeviationCheckInterval = DefaultDeviationCheckInterval
	}
	interval, err := time.ParseDuration(cfg.DeviationCheckInterval)
	if err != nil || interval <= 0 {
		return nil, fmt.Errorf("deviation_check_interval 必须是正的时间间隔 (如 1m), 当前为 %q", cfg.DeviationCheckInterval)
	}

	ratios := make(map[string]float64, len(cfg.Ratios))
	for asset, weight := range cfg.Ratios {
		asset = strings.ToUpper(strings.TrimSpace(asset))
		if asset == "" {
			return nil, fmt.Errorf("ratios 中存在空的资产名称")
		}
		// USDT 作为现金资产参与比例; 其它资产必须填基础资产而非交易对。
		if asset != quoteAsset && strings.HasSuffix(asset, quoteAsset) {
			return nil, fmt.Errorf("ratios 请填写基础资产(如 BTC), 而不是交易对 %s", asset)
		}
		if weight <= 0 {
			return nil, fmt.Errorf("%s 的目标比例必须大于 0", asset)
		}
		if _, exists := ratios[asset]; exists {
			return nil, fmt.Errorf("资产 %s 重复配置", asset)
		}
		ratios[asset] = weight
	}
	if len(ratios) == 0 {
		return nil, fmt.Errorf("ratios 不能为空")
	}
	cfg.Ratios = ratios

	return &cfg, nil
}
