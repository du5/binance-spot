package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRebalanceLifecycle(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	started := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	id, err := st.StartRebalance(ctx, started)
	if err != nil {
		t.Fatalf("StartRebalance: %v", err)
	}

	positions := []PositionRecord{
		{Asset: "BTC", Symbol: "BTCUSDT", Ratio: 40, Free: 1, Bid: 100, Ask: 101, CurrentValue: 100, TargetValue: 90},
		{Asset: "USDT", Symbol: "USDT", Ratio: 60, Free: 10, Bid: 1, Ask: 1, CurrentValue: 10, TargetValue: 20},
	}
	if err := st.RecordSnapshot(ctx, id, 110, 10, positions); err != nil {
		t.Fatalf("RecordSnapshot: %v", err)
	}

	order := OrderRecord{
		CreatedAt: started.Add(2 * time.Second), Symbol: "BTCUSDT", Side: "BUY", OrderID: 42,
		LimitPrice: 101, Quantity: 0.5, ExecutedQty: 0.5, QuoteAmount: 50.5, Status: "FILLED",
	}
	if err := st.RecordOrder(ctx, id, order); err != nil {
		t.Fatalf("RecordOrder: %v", err)
	}
	if err := st.FinishRebalance(ctx, id, 5, 4, "completed", ""); err != nil {
		t.Fatalf("FinishRebalance: %v", err)
	}

	runs, err := st.ListRebalances(ctx)
	if err != nil {
		t.Fatalf("ListRebalances: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("run count = %d, want 1", len(runs))
	}

	run := runs[0]
	if run.ID != id || run.Status != "completed" {
		t.Fatalf("run = %#v, want id %d completed", run, id)
	}
	if run.TotalValue != 110 || run.UsdtBefore != 10 || run.UsdtAfter != 5 || run.BuyBudget != 4 {
		t.Fatalf("run totals = %#v, want 110/10/5/4", run)
	}
	if run.FinishedAt == "" {
		t.Fatal("FinishedAt is empty")
	}
	if len(run.Positions) != 2 || run.Positions[0].Asset != "BTC" || run.Positions[1].Asset != "USDT" {
		t.Fatalf("positions = %#v, want BTC and USDT", run.Positions)
	}
	if len(run.Orders) != 1 {
		t.Fatalf("orders = %#v, want 1", run.Orders)
	}
	got := run.Orders[0]
	if got.OrderID != 42 || got.Side != "BUY" || got.Status != "FILLED" || got.QuoteAmount != 50.5 {
		t.Fatalf("order = %#v, want order 42 BUY FILLED 50.5", got)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("order CreatedAt is zero")
	}
}

func TestListRebalancesEmpty(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	runs, err := st.ListRebalances(context.Background())
	if err != nil {
		t.Fatalf("ListRebalances: %v", err)
	}
	if runs == nil || len(runs) != 0 {
		t.Fatalf("runs = %#v, want empty slice", runs)
	}
}

func TestAllocationCandles(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "candles.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	emptyTs, err := st.LatestAllocationCandleTs(ctx)
	if err != nil {
		t.Fatalf("LatestAllocationCandleTs empty: %v", err)
	}
	if emptyTs != 0 {
		t.Fatalf("empty latest ts = %d, want 0", emptyTs)
	}
	makeCandle := func(symbol string, ts int64, weight, value float64) AllocationCandle {
		return AllocationCandle{
			Symbol: symbol, Ts: ts,
			WeightOpen: weight, WeightHigh: weight + 1, WeightLow: weight - 1, WeightClose: weight,
			ValueOpen: value, ValueHigh: value + 2, ValueLow: value - 2, ValueClose: value,
			TargetWeight: 40,
		}
	}
	if err := st.UpsertAllocationCandles(ctx, []AllocationCandle{
		makeCandle("BTCUSDT", 100, 40, 400),
		makeCandle("BTCUSDT", 101, 41, 410),
		makeCandle(TotalAssetSymbol, 100, 0, 1000),
	}); err != nil {
		t.Fatalf("UpsertAllocationCandles: %v", err)
	}
	// 同一 (symbol, ts) 应覆盖更新, 不产生重复行。
	if err := st.UpsertAllocationCandles(ctx, []AllocationCandle{
		makeCandle("BTCUSDT", 100, 42, 420),
	}); err != nil {
		t.Fatalf("UpsertAllocationCandles overwrite: %v", err)
	}

	latestTs, err := st.LatestAllocationCandleTs(ctx)
	if err != nil {
		t.Fatalf("LatestAllocationCandleTs: %v", err)
	}
	if latestTs != 101 {
		t.Fatalf("latest ts = %d, want 101", latestTs)
	}

	latest, err := st.ListRecentAllocationCandles(ctx, "BTCUSDT", 1)
	if err != nil {
		t.Fatalf("ListRecentAllocationCandles latest: %v", err)
	}
	if len(latest) != 1 || latest[0].Ts != 101 {
		t.Fatalf("latest = %#v, want ts 101", latest)
	}

	candles, err := st.ListRecentAllocationCandles(ctx, "BTCUSDT", 10)
	if err != nil {
		t.Fatalf("ListRecentAllocationCandles: %v", err)
	}
	if len(candles) != 2 || candles[0].Ts != 100 || candles[1].Ts != 101 {
		t.Fatalf("candles = %#v, want ts 100 then 101", candles)
	}
	if candles[0].WeightOpen != 42 || candles[0].WeightClose != 42 || candles[0].ValueClose != 420 {
		t.Fatalf("overwritten candle = %#v, want weight 42 value 420", candles[0])
	}
	if candles[0].TargetWeight != 40 {
		t.Fatalf("target weight = %v, want 40", candles[0].TargetWeight)
	}

	total, err := st.ListRecentAllocationCandles(ctx, TotalAssetSymbol, 10)
	if err != nil {
		t.Fatalf("ListRecentAllocationCandles total: %v", err)
	}
	if len(total) != 1 || total[0].ValueClose != 1000 {
		t.Fatalf("total candles = %#v, want value 1000", total)
	}

}

func TestAggregateAllocationCandles(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "aggregate.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.UpsertAllocationCandles(ctx, []AllocationCandle{
		{Symbol: "BTCUSDT", Ts: 60, WeightOpen: 40, WeightHigh: 41, WeightLow: 39, WeightClose: 40, ValueOpen: 400, ValueHigh: 410, ValueLow: 390, ValueClose: 400, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 61, WeightOpen: 40, WeightHigh: 43, WeightLow: 38, WeightClose: 42, ValueOpen: 400, ValueHigh: 430, ValueLow: 380, ValueClose: 420, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 180, WeightOpen: 42, WeightHigh: 45, WeightLow: 41, WeightClose: 44, ValueOpen: 420, ValueHigh: 450, ValueLow: 410, ValueClose: 440, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 181, WeightOpen: 44, WeightHigh: 46, WeightLow: 43, WeightClose: 45, ValueOpen: 440, ValueHigh: 460, ValueLow: 430, ValueClose: 450, TargetWeight: 36},
		{Symbol: TotalAssetSymbol, Ts: 60, ValueOpen: 1000, ValueHigh: 1100, ValueLow: 900, ValueClose: 1050},
		{Symbol: TotalAssetSymbol, Ts: 180, ValueOpen: 1050, ValueHigh: 1200, ValueLow: 1000, ValueClose: 1150},
	}); err != nil {
		t.Fatalf("UpsertAllocationCandles: %v", err)
	}

	candles, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", 60, 2)
	if err != nil {
		t.Fatalf("ListAggregatedAllocationCandles: %v", err)
	}
	if len(candles) != 2 {
		t.Fatalf("candles = %#v, want 2", candles)
	}
	first, second := candles[0], candles[1]
	if first.Ts != 60 || first.WeightOpen != 40 || first.WeightHigh != 43 || first.WeightLow != 38 || first.WeightClose != 42 ||
		first.ValueOpen != 400 || first.ValueHigh != 430 || first.ValueLow != 380 || first.ValueClose != 420 || first.TargetWeight != 36 {
		t.Fatalf("first candle = %#v", first)
	}
	if second.Ts != 180 || second.WeightOpen != 42 || second.WeightHigh != 46 || second.WeightLow != 41 || second.WeightClose != 45 ||
		second.ValueOpen != 420 || second.ValueHigh != 460 || second.ValueLow != 410 || second.ValueClose != 450 {
		t.Fatalf("second candle = %#v", second)
	}

	last, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", 60, 1)
	if err != nil {
		t.Fatalf("ListAggregatedAllocationCandles limit 1: %v", err)
	}
	if len(last) != 1 || last[0].Ts != 180 {
		t.Fatalf("last = %#v, want only bucket 180", last)
	}

	total, err := st.ListAggregatedAllocationCandles(ctx, TotalAssetSymbol, 60, 2)
	if err != nil {
		t.Fatalf("ListAggregatedAllocationCandles total: %v", err)
	}
	if len(total) != 2 || total[0].ValueOpen != 1000 || total[0].ValueHigh != 1100 || total[1].ValueClose != 1150 {
		t.Fatalf("total = %#v", total)
	}

	empty, err := st.ListAggregatedAllocationCandles(ctx, "NOPEUSDT", 60, 2)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty = %v, %v", empty, err)
	}
}
