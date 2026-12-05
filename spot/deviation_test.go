package spot

import (
	"math"
	"testing"
)

func TestBuildAllocation(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BTC", symbol: "BTCUSDT", ratio: 40, free: 50, bid: 1, ask: 1},
			{asset: "ETH", symbol: "ETHUSDT", ratio: 60, free: 50, bid: 1, ask: 1},
		},
	}

	allocation := buildAllocation(snapshot, 5)
	if allocation.TotalValue != 100 {
		t.Fatalf("TotalValue = %v, want 100", allocation.TotalValue)
	}
	if math.Abs(allocation.MaxDeviation-10) > 1e-9 {
		t.Fatalf("MaxDeviation = %v, want 10", allocation.MaxDeviation)
	}
	if len(allocation.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(allocation.Rows))
	}
	// 按目标权重降序: ETH 60 在前, BTC 40 在后。
	if allocation.Rows[0].Asset != "ETH" || allocation.Rows[1].Asset != "BTC" {
		t.Fatalf("rows = %#v, want ETH then BTC", allocation.Rows)
	}
	if math.Abs(allocation.Rows[1].TargetWeight-40) > 1e-9 ||
		math.Abs(allocation.Rows[1].CurrentWeight-50) > 1e-9 {
		t.Fatalf("BTC row = %#v, want target 40 current 50", allocation.Rows[1])
	}
}

func TestBuildAllocationIncludesUSDT(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BTC", symbol: "BTCUSDT", ratio: 40, free: 30, bid: 1, ask: 1},
		},
		usdtFree:  70,
		usdtRatio: 60,
	}

	allocation := buildAllocation(snapshot, 5)
	if math.Abs(allocation.MaxDeviation-10) > 1e-9 {
		t.Fatalf("MaxDeviation = %v, want 10", allocation.MaxDeviation)
	}
	if len(allocation.Rows) != 2 || allocation.Rows[0].Asset != "USDT" {
		t.Fatalf("rows = %#v, want USDT first by target weight", allocation.Rows)
	}
}

func TestBuildAllocationEmptyPortfolio(t *testing.T) {
	allocation := buildAllocation(&portfolioSnapshot{}, 5)
	if allocation.MaxDeviation != 0 || allocation.TotalValue != 0 || len(allocation.Rows) != 0 {
		t.Fatalf("allocation = %#v, want empty", allocation)
	}
}
