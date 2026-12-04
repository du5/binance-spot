package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const (
	// DefaultSchedule 为 UTC 每月 2 号 00:00。
	DefaultSchedule = "0 0 2 * *"
	// DefaultDepthLimit 为查询订单薄时使用的档位数量。
	DefaultDepthLimit = 500
	quoteAsset        = "USDT"
)

// Config 为再平衡配置。
type Config struct {
	// Schedule 是 cron 表达式, 按 UTC 时区解释。
	Schedule string `json:"schedule"`
	// MaxSlippage 是允许的最大滑点比例, 例如 0.005 表示 0.5%。
	MaxSlippage float64 `json:"max_slippage"`
	// DepthLimit 是下单前查询订单薄的档位数量。
	DepthLimit int `json:"depth_limit"`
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

	ratios := make(map[string]float64, len(cfg.Ratios))
	for asset, weight := range cfg.Ratios {
		asset = strings.ToUpper(strings.TrimSpace(asset))
		if asset == "" {
			return nil, fmt.Errorf("ratios 中存在空的资产名称")
		}
		if asset == quoteAsset {
			return nil, fmt.Errorf("ratios 不能包含计价资产 %s", quoteAsset)
		}
		if strings.HasSuffix(asset, quoteAsset) {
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
