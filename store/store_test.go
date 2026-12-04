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
