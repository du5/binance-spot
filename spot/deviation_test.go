package spot

import (
	"math"
	"testing"
)

func TestMaxWeightDeviation(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BTC", ratio: 40, free: 50, bid: 1, ask: 1},
			{asset: "ETH", ratio: 60, free: 50, bid: 1, ask: 1},
		},
	}

	got := maxWeightDeviation(snapshot)
	if math.Abs(got-10) > 1e-9 {
		t.Fatalf("maxWeightDeviation = %v, want 10", got)
	}
}

func TestMaxWeightDeviationIncludesUSDT(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BTC", ratio: 40, free: 30, bid: 1, ask: 1},
		},
		usdtFree:  70,
		usdtRatio: 60,
	}

	got := maxWeightDeviation(snapshot)
	if math.Abs(got-10) > 1e-9 {
		t.Fatalf("maxWeightDeviation = %v, want 10", got)
	}
}

func TestMaxWeightDeviationEmptyPortfolio(t *testing.T) {
	if got := maxWeightDeviation(&portfolioSnapshot{}); got != 0 {
		t.Fatalf("maxWeightDeviation = %v, want 0", got)
	}
}
