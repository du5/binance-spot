package spot

import (
	"context"
	"math"
)

// MaxDeviation 返回配置资产当前占比与目标占比的最大绝对偏离（百分点）。
// 只统计 ratios 中配置的资产; 配置了 USDT 时也包含 USDT 现金仓位。
func (s *Spot) MaxDeviation(ctx context.Context, ratios map[string]float64) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot, err := s.loadPortfolio(ctx, ratios, nil)
	if err != nil {
		return 0, err
	}
	return maxWeightDeviation(snapshot), nil
}

// maxWeightDeviation 计算持仓快照中的最大权重偏离（百分点）。
func maxWeightDeviation(snapshot *portfolioSnapshot) float64 {
	weightTotal := totalRatio(snapshot.positions) + snapshot.usdtRatio
	totalValue := 0.0
	for _, position := range snapshot.positions {
		totalValue += (position.free + position.locked) * position.midPrice()
	}
	if snapshot.usdtRatio > 0 {
		totalValue += snapshot.usdtFree + snapshot.usdtLocked
	}
	if totalValue <= 0 || weightTotal <= 0 {
		return 0
	}

	maxDeviation := 0.0
	compare := func(value, ratio float64) {
		currentPercent := value / totalValue * 100
		targetPercent := ratio / weightTotal * 100
		deviation := math.Abs(currentPercent - targetPercent)
		if deviation > maxDeviation {
			maxDeviation = deviation
		}
	}
	for _, position := range snapshot.positions {
		compare((position.free+position.locked)*position.midPrice(), position.ratio)
	}
	if snapshot.usdtRatio > 0 {
		compare(snapshot.usdtFree+snapshot.usdtLocked, snapshot.usdtRatio)
	}
	return maxDeviation
}
