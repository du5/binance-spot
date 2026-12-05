package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"binance-spot/spot"
	"binance-spot/store"
)

func newTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	ctx := context.Background()
	id, err := st.StartRebalance(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("StartRebalance: %v", err)
	}
	if err := st.RecordSnapshot(ctx, id, 100, 10, []store.PositionRecord{
		{Asset: "BTC", Symbol: "BTCUSDT", Ratio: 50, Free: 1, Bid: 100, Ask: 101, CurrentValue: 100, TargetValue: 50},
	}); err != nil {
		t.Fatalf("RecordSnapshot: %v", err)
	}
	if err := st.RecordOrder(ctx, id, store.OrderRecord{
		CreatedAt: time.Now().UTC(), Symbol: "BTCUSDT", Side: "SELL", OrderID: 7,
		LimitPrice: 99, Quantity: 0.5, ExecutedQty: 0.5, QuoteAmount: 49.5, Status: "FILLED",
	}); err != nil {
		t.Fatalf("RecordOrder: %v", err)
	}
	if err := st.FinishRebalance(ctx, id, 10, 0, "completed", ""); err != nil {
		t.Fatalf("FinishRebalance: %v", err)
	}

	return New(st), st
}

func TestRebalancesAPI(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/rebalances", nil)
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.Contains(contentType, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}

	var runs []store.Rebalance
	if err := json.Unmarshal(recorder.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("run count = %d, want 1", len(runs))
	}
	if runs[0].Status != "completed" || len(runs[0].Positions) != 1 || len(runs[0].Orders) != 1 {
		t.Fatalf("run = %#v, want completed with 1 position and 1 order", runs[0])
	}
}

func TestAllocationAPI(t *testing.T) {
	server, _ := newTestServer(t)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/allocation", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status before first check = %d, want 503", recorder.Code)
	}

	server.SetAllocation(&spot.Allocation{
		UpdatedAt:     time.Now().UTC(),
		TotalValue:    100,
		MaxDeviation:  3.5,
		Threshold:     5,
		CheckSchedule: "0 0 * * *",
		Rows: []spot.AllocationRow{
			{Asset: "BTC", Symbol: "BTCUSDT", TargetWeight: 50, CurrentWeight: 53.5, Deviation: 3.5, Price: 100, Free: 0.5, CurrentValue: 50, TargetValue: 50, GapValue: 0},
		},
	})

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/allocation", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}

	var allocation spot.Allocation
	if err := json.Unmarshal(recorder.Body.Bytes(), &allocation); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if allocation.MaxDeviation != 3.5 || allocation.CheckSchedule != "0 0 * * *" || len(allocation.Rows) != 1 {
		t.Fatalf("allocation = %#v", allocation)
	}
}

func TestIndexPage(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "再平衡记录") || !strings.Contains(body, "/api/rebalances") {
		t.Fatalf("index page does not look right")
	}
}

func TestAPIMethodNotAllowed(t *testing.T) {
	server, _ := newTestServer(t)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/rebalances", nil)
	server.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
}
