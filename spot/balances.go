package spot

import (
	"context"
	"fmt"
)

// AssetBalance 是单个资产的可用与冻结余额。
type AssetBalance struct {
	Free   float64
	Locked float64
}

// Balances 返回账户所有资产的可用与冻结余额。
func (s *Spot) Balances(ctx context.Context) (map[string]AssetBalance, error) {
	balances, err := s.getBalances(ctx)
	if err != nil {
		return nil, err
	}

	result := make(map[string]AssetBalance, len(balances))
	for asset, balance := range balances {
		free, err := parseNonNegativeFloat(balance.Free)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 可用余额失败: %w", asset, err)
		}
		locked, err := parseNonNegativeFloat(balance.Locked)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 冻结余额失败: %w", asset, err)
		}
		result[asset] = AssetBalance{Free: free, Locked: locked}
	}
	return result, nil
}
