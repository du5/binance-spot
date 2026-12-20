package store

import (
	"context"
	"database/sql"
	"fmt"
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

func TestAggregateAllocationCandleChain(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	rows := []AllocationCandle{
		{Symbol: "BTCUSDT", Ts: 0, WeightOpen: 40, WeightHigh: 41, WeightLow: 39, WeightClose: 40.5, ValueOpen: 100, ValueHigh: 110, ValueLow: 90, ValueClose: 101, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 60, WeightOpen: 40.5, WeightHigh: 42, WeightLow: 39.5, WeightClose: 41, ValueOpen: 101, ValueHigh: 120, ValueLow: 95, ValueClose: 115, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 900, WeightOpen: 41, WeightHigh: 43, WeightLow: 40, WeightClose: 42, ValueOpen: 115, ValueHigh: 130, ValueLow: 100, ValueClose: 125, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 3600, WeightOpen: 42, WeightHigh: 44, WeightLow: 41, WeightClose: 43, ValueOpen: 125, ValueHigh: 140, ValueLow: 120, ValueClose: 135, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 14400, WeightOpen: 43, WeightHigh: 45, WeightLow: 42, WeightClose: 44, ValueOpen: 135, ValueHigh: 150, ValueLow: 130, ValueClose: 145, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 86400, WeightOpen: 44, WeightHigh: 46, WeightLow: 43, WeightClose: 45, ValueOpen: 145, ValueHigh: 160, ValueLow: 140, ValueClose: 155, TargetWeight: 36},
	}
	if err := st.UpsertAllocationCandles(ctx, rows); err != nil {
		t.Fatalf("UpsertAllocationCandles: %v", err)
	}

	type want struct {
		ts                     int64
		open, high, low, close float64
	}
	check := func(intervalSec, wantCount int, wants []want) {
		t.Helper()
		candles, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", intervalSec, 100)
		if err != nil {
			t.Fatalf("ListAggregatedAllocationCandles(%d): %v", intervalSec, err)
		}
		if len(candles) != wantCount {
			t.Fatalf("interval %d len = %d, want %d: %#v", intervalSec, len(candles), wantCount, candles)
		}
		for i, w := range wants {
			c := candles[i]
			if c.Ts != w.ts || c.ValueOpen != w.open || c.ValueHigh != w.high || c.ValueLow != w.low || c.ValueClose != w.close {
				t.Fatalf("interval %d candle[%d] = %#v, want ts=%d O/H/L/C=%v/%v/%v/%v",
					intervalSec, i, c, w.ts, w.open, w.high, w.low, w.close)
			}
		}
	}

	check(1, 6, []want{
		{0, 100, 110, 90, 101}, {60, 101, 120, 95, 115}, {900, 115, 130, 100, 125},
		{3600, 125, 140, 120, 135}, {14400, 135, 150, 130, 145}, {86400, 145, 160, 140, 155},
	})
	check(60, 6, []want{
		{0, 100, 110, 90, 101}, {60, 101, 120, 95, 115}, {900, 115, 130, 100, 125},
		{3600, 125, 140, 120, 135}, {14400, 135, 150, 130, 145}, {86400, 145, 160, 140, 155},
	})
	check(900, 5, []want{
		{0, 100, 120, 90, 115}, {900, 115, 130, 100, 125}, {3600, 125, 140, 120, 135},
		{14400, 135, 150, 130, 145}, {86400, 145, 160, 140, 155},
	})
	check(3600, 4, []want{
		{0, 100, 130, 90, 125}, {3600, 125, 140, 120, 135}, {14400, 135, 150, 130, 145}, {86400, 145, 160, 140, 155},
	})
	check(14400, 3, []want{
		{0, 100, 140, 90, 135}, {14400, 135, 150, 130, 145}, {86400, 145, 160, 140, 155},
	})
	check(86400, 2, []want{
		{0, 100, 150, 90, 145}, {86400, 145, 160, 140, 155},
	})
}

func TestOpenMigratesLegacyAllocationCandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	stmts := []string{
		`CREATE TABLE allocation_candles (
			symbol TEXT NOT NULL,
			ts INTEGER NOT NULL,
			weight_open REAL NOT NULL DEFAULT 0,
			weight_high REAL NOT NULL DEFAULT 0,
			weight_low REAL NOT NULL DEFAULT 0,
			weight_close REAL NOT NULL DEFAULT 0,
			value_open REAL NOT NULL DEFAULT 0,
			value_high REAL NOT NULL DEFAULT 0,
			value_low REAL NOT NULL DEFAULT 0,
			value_close REAL NOT NULL DEFAULT 0,
			target_weight REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (symbol, ts)
		);`,
		`INSERT INTO allocation_candles(symbol, ts, weight_open, weight_high, weight_low, weight_close, value_open, value_high, value_low, value_close, target_weight)
		 VALUES('BTCUSDT', 60, 40, 42, 39, 41, 400, 420, 390, 410, 36);`,
		`INSERT INTO allocation_candles(symbol, ts, weight_open, weight_high, weight_low, weight_close, value_open, value_high, value_low, value_close, target_weight)
		 VALUES('BTCUSDT', 180, 41, 45, 40, 44, 410, 450, 400, 440, 36);`,
	}
	for _, stmt := range stmts {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("init legacy db: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	legacyCount := 0
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'allocation_candles'`).Scan(&legacyCount); err != nil {
		t.Fatalf("query legacy table: %v", err)
	}
	if legacyCount != 0 {
		t.Fatalf("legacy allocation_candles still exists")
	}

	recent, err := st.ListRecentAllocationCandles(ctx, "BTCUSDT", 10)
	if err != nil {
		t.Fatalf("ListRecentAllocationCandles: %v", err)
	}
	if len(recent) != 2 || recent[0].Ts != 60 || recent[1].Ts != 180 {
		t.Fatalf("recent = %#v, want 60 then 180", recent)
	}

	minute, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", 60, 10)
	if err != nil {
		t.Fatalf("ListAggregatedAllocationCandles(60): %v", err)
	}
	if len(minute) != 2 || minute[0].Ts != 60 || minute[1].Ts != 180 || minute[1].ValueClose != 440 {
		t.Fatalf("minute = %#v, want buckets 60 and 180 with close 440", minute)
	}
	quarter, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", 900, 10)
	if err != nil {
		t.Fatalf("ListAggregatedAllocationCandles(900): %v", err)
	}
	if len(quarter) != 1 || quarter[0].Ts != 0 || quarter[0].ValueOpen != 400 || quarter[0].ValueHigh != 450 || quarter[0].ValueClose != 440 {
		t.Fatalf("15m = %#v, want one bucket 0 O/H/C 400/450/440", quarter)
	}
}

func TestPruneAllocationCandles(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "prune.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	nowUnix := now.Unix()
	insert := func(table string, ts int64) {
		t.Helper()
		if _, err := st.db.Exec(fmt.Sprintf(`INSERT INTO %s(symbol, ts) VALUES('TEST', ?)`, table), ts); err != nil {
			t.Fatalf("insert %s ts %d: %v", table, ts, err)
		}
	}
	oldOrBoundary := make(map[string][2]int64)
	for i, spec := range allocationTableSpecs {
		if spec.retention > 0 {
			align := spec.intervalSec
			if i+1 < len(allocationTableSpecs) {
				align = allocationTableSpecs[i+1].intervalSec
			}
			cutoff := now.Add(-spec.retention).Unix()
			cutoff = (cutoff / align) * align
			oldTs := cutoff - spec.intervalSec
			boundaryTs := cutoff
			insert(spec.table, oldTs)
			insert(spec.table, boundaryTs)
			oldOrBoundary[spec.table] = [2]int64{oldTs, boundaryTs}
			continue
		}
		oldTs := now.Add(-10 * 365 * 24 * time.Hour).Unix()
		oldTs = (oldTs / spec.intervalSec) * spec.intervalSec
		newTs := (nowUnix / spec.intervalSec) * spec.intervalSec
		insert(spec.table, oldTs)
		insert(spec.table, newTs)
		oldOrBoundary[spec.table] = [2]int64{oldTs, newTs}
	}

	if err := st.PruneAllocationCandles(ctx, now); err != nil {
		t.Fatalf("PruneAllocationCandles: %v", err)
	}

	for _, spec := range allocationTableSpecs {
		tsPair := oldOrBoundary[spec.table]
		var oldCount, boundaryCount int
		if err := st.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE symbol = 'TEST' AND ts = ?`, spec.table), tsPair[0]).Scan(&oldCount); err != nil {
			t.Fatalf("count old %s: %v", spec.table, err)
		}
		if err := st.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE symbol = 'TEST' AND ts = ?`, spec.table), tsPair[1]).Scan(&boundaryCount); err != nil {
			t.Fatalf("count boundary %s: %v", spec.table, err)
		}
		wantOld := 1
		if spec.retention > 0 {
			wantOld = 0
		}
		if oldCount != wantOld || boundaryCount != 1 {
			t.Fatalf("%s old=%d (want %d), boundary/new=%d (want 1)", spec.table, oldCount, wantOld, boundaryCount)
		}
	}
}

func TestIntervalCandlesAndMeta(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "interval.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	if ts, err := st.EarliestAllocationCandleTs(ctx, 14400); err != nil || ts != 0 {
		t.Fatalf("Earliest empty = %d, %v; want 0, nil", ts, err)
	}
	if err := st.UpsertIntervalAllocationCandles(ctx, 14400, []AllocationCandle{
		{Symbol: "BTCUSDT", Ts: 14400, ValueOpen: 100, ValueHigh: 110, ValueLow: 90, ValueClose: 105},
	}); err != nil {
		t.Fatalf("UpsertIntervalAllocationCandles: %v", err)
	}
	if ts, err := st.EarliestAllocationCandleTs(ctx, 14400); err != nil || ts != 14400 {
		t.Fatalf("Earliest = %d, %v; want 14400, nil", ts, err)
	}
	rows, err := st.ListAggregatedAllocationCandles(ctx, "BTCUSDT", 14400, 10)
	if err != nil || len(rows) != 1 || rows[0].ValueClose != 105 {
		t.Fatalf("4h rows = %#v, err=%v", rows, err)
	}

	if val, err := st.GetKlineMeta(ctx, "missing"); err != nil || val != "" {
		t.Fatalf("GetKlineMeta missing = %q, %v; want empty, nil", val, err)
	}
	if err := st.SetKlineMeta(ctx, "test_key", "1"); err != nil {
		t.Fatalf("SetKlineMeta: %v", err)
	}
	if val, err := st.GetKlineMeta(ctx, "test_key"); err != nil || val != "1" {
		t.Fatalf("GetKlineMeta = %q, %v; want 1, nil", val, err)
	}
	if err := st.SetKlineMeta(ctx, "test_key", "2"); err != nil {
		t.Fatalf("SetKlineMeta update: %v", err)
	}
	if val, err := st.GetKlineMeta(ctx, "test_key"); err != nil || val != "2" {
		t.Fatalf("GetKlineMeta updated = %q, %v; want 2, nil", val, err)
	}
}
