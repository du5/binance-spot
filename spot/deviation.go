package spot

import (
	"context"
	"math"
	"sort"
	"time"
)

// AllocationRow 是实时资产配置表中的一行。
type AllocationRow struct {
	Asset         string  `json:"asset"`
	Symbol        string  `json:"symbol"`
	TargetWeight  float64 `json:"target_weight"`
	CurrentWeight float64 `json:"current_weight"`
	Deviation     float64 `json:"deviation"` // 当前占比 - 目标占比, 百分点
	Price         float64 `json:"price"`
	Free          float64 `json:"free"`
	Locked        float64 `json:"locked"`
	CurrentValue  float64 `json:"current_value"`
	TargetValue   float64 `json:"target_value"`
	GapValue      float64 `json:"gap_value"` // 当前价值 - 目标价值
}

// Allocation 是每分钟持仓检查生成的实时资产配置快照。
type Allocation struct {
	UpdatedAt     time.Time       `json:"updated_at"`
	TotalValue    float64         `json:"total_value"`
	MaxDeviation  float64         `json:"max_deviation"`
	Threshold     float64         `json:"threshold"`
	CheckInterval string          `json:"check_interval,omitempty"`
	Rows          []AllocationRow `json:"rows"`
}

// ComputeAllocation 拉取最新持仓与买一/卖一价, 生成资产配置表并计算最大偏离（百分点）。
func (s *Spot) ComputeAllocation(ctx context.Context, ratios map[string]float64, threshold float64) (*Allocation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot, err := s.loadPortfolio(ctx, ratios, nil)
	if err != nil {
		return nil, err
	}
	allocation := buildAllocation(snapshot, threshold)
	allocation.UpdatedAt = time.Now().UTC()
	return allocation, nil
}

// buildAllocation 根据持仓快照计算各资产的当前/目标权重与偏离。
func buildAllocation(snapshot *portfolioSnapshot, threshold float64) *Allocation {
	allocation := &Allocation{Threshold: threshold, Rows: make([]AllocationRow, 0)}
	weightTotal := totalRatio(snapshot.positions) + snapshot.usdtRatio
	totalValue := 0.0
	for _, position := range snapshot.positions {
		totalValue += (position.free + position.locked) * position.midPrice()
	}
	if snapshot.usdtRatio > 0 {
		totalValue += snapshot.usdtFree + snapshot.usdtLocked
	}
	allocation.TotalValue = totalValue
	if totalValue <= 0 || weightTotal <= 0 {
		return allocation
	}

	appendRow := func(asset, symbol string, ratio, free, locked, price, value float64) {
		targetWeight := ratio / weightTotal * 100
		currentWeight := value / totalValue * 100
		targetValue := totalValue * ratio / weightTotal
		deviation := currentWeight - targetWeight
		allocation.Rows = append(allocation.Rows, AllocationRow{
			Asset:         asset,
			Symbol:        symbol,
			TargetWeight:  targetWeight,
			CurrentWeight: currentWeight,
			Deviation:     deviation,
			Price:         price,
			Free:          free,
			Locked:        locked,
			CurrentValue:  value,
			TargetValue:   targetValue,
			GapValue:      value - targetValue,
		})
		if math.Abs(deviation) > allocation.MaxDeviation {
			allocation.MaxDeviation = math.Abs(deviation)
		}
	}

	for _, position := range snapshot.positions {
		price := position.midPrice()
		appendRow(position.asset, position.symbol, position.ratio, position.free, position.locked, price,
			(position.free+position.locked)*price)
	}
	if snapshot.usdtRatio > 0 {
		appendRow(quoteAsset, quoteAsset, snapshot.usdtRatio, snapshot.usdtFree, snapshot.usdtLocked, 1,
			snapshot.usdtFree+snapshot.usdtLocked)
	}

	sort.Slice(allocation.Rows, func(i, j int) bool {
		if allocation.Rows[i].TargetWeight == allocation.Rows[j].TargetWeight {
			return allocation.Rows[i].Asset < allocation.Rows[j].Asset
		}
		return allocation.Rows[i].TargetWeight > allocation.Rows[j].TargetWeight
	})
	return allocation
}
