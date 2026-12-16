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

func TestKlinePage(t *testing.T) {
	server, _ := newTestServer(t)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/kline", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	body := recorder.Body.String()
	for _, want := range []string{"资产 K 线", "/ws", `data-interval="1s"`, `data-interval="1m"`, `data-interval="15m"`, `data-interval="1h"`, `data-interval="4h"`, `data-interval="1d"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("kline page missing %q", want)
		}
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/kline", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", recorder.Code)
	}
}

func TestKlineAPI(t *testing.T) {
	server, st := newTestServer(t)
	ctx := context.Background()
	if err := st.UpsertAllocationCandles(ctx, []store.AllocationCandle{
		{Symbol: "BTCUSDT", Ts: 60, WeightOpen: 40, WeightHigh: 41, WeightLow: 39, WeightClose: 40, ValueOpen: 400, ValueHigh: 410, ValueLow: 390, ValueClose: 400, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 61, WeightOpen: 40, WeightHigh: 43, WeightLow: 38, WeightClose: 42, ValueOpen: 400, ValueHigh: 430, ValueLow: 380, ValueClose: 420, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 180, WeightOpen: 42, WeightHigh: 45, WeightLow: 41, WeightClose: 44, ValueOpen: 420, ValueHigh: 450, ValueLow: 410, ValueClose: 440, TargetWeight: 36},
		{Symbol: "BTCUSDT", Ts: 181, WeightOpen: 44, WeightHigh: 46, WeightLow: 43, WeightClose: 45, ValueOpen: 440, ValueHigh: 460, ValueLow: 430, ValueClose: 450, TargetWeight: 36},
		{Symbol: store.TotalAssetSymbol, Ts: 60, ValueOpen: 1000, ValueHigh: 1100, ValueLow: 900, ValueClose: 1050},
		{Symbol: store.TotalAssetSymbol, Ts: 180, ValueOpen: 1050, ValueHigh: 1200, ValueLow: 1000, ValueClose: 1150},
	}); err != nil {
		t.Fatalf("UpsertAllocationCandles: %v", err)
	}

	// 资产占比: 1 分钟聚合, 最后 2 根 (60-61s 合并为 60000, 180-181s 合并为 180000)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/kline?metric=weight&symbol=BTCUSDT&interval=1m&limit=2", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("weight status = %d, want 200", recorder.Code)
	}
	var weightResp klineResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &weightResp); err != nil {
		t.Fatalf("decode weight response: %v", err)
	}
	if weightResp.Metric != "weight" || weightResp.Symbol != "BTCUSDT" || weightResp.Interval != "1m" || weightResp.TargetWeight != 36 || len(weightResp.Candles) != 2 {
		t.Fatalf("weight response = %#v", weightResp)
	}
	first := weightResp.Candles[0]
	if first.T != 60000 || first.O != 40 || first.H != 43 || first.L != 38 || first.C != 42 {
		t.Fatalf("first weight candle = %#v", first)
	}
	second := weightResp.Candles[1]
	if second.T != 180000 || second.O != 42 || second.H != 46 || second.L != 41 || second.C != 45 {
		t.Fatalf("second weight candle = %#v", second)
	}

	// 默认周期为 1m
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/kline?metric=weight&symbol=BTCUSDT&limit=1", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("default interval status = %d, want 200", recorder.Code)
	}
	var defaultResp klineResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &defaultResp); err != nil {
		t.Fatalf("decode default interval response: %v", err)
	}
	if defaultResp.Interval != "1m" || len(defaultResp.Candles) != 1 || defaultResp.Candles[0].T != 180000 {
		t.Fatalf("default interval response = %#v", defaultResp)
	}

	// 持仓价值: 最后 1 根
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/kline?metric=value&symbol=BTCUSDT&interval=1m&limit=1", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("value status = %d, want 200", recorder.Code)
	}
	var valueResp klineResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &valueResp); err != nil {
		t.Fatalf("decode value response: %v", err)
	}
	if valueResp.Metric != "value" || len(valueResp.Candles) != 1 || valueResp.TargetWeight != 0 {
		t.Fatalf("value response = %#v", valueResp)
	}
	valueCandle := valueResp.Candles[0]
	if valueCandle.T != 180000 || valueCandle.O != 420 || valueCandle.H != 460 || valueCandle.L != 410 || valueCandle.C != 450 {
		t.Fatalf("value candle = %#v", valueCandle)
	}

	// 组合总资产: 不需要 symbol
	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/kline?metric=total&interval=1m&limit=2", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("total status = %d, want 200", recorder.Code)
	}
	var totalResp klineResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &totalResp); err != nil {
		t.Fatalf("decode total response: %v", err)
	}
	if totalResp.Metric != "total" || totalResp.Interval != "1m" || len(totalResp.Candles) != 2 {
		t.Fatalf("total response = %#v", totalResp)
	}
	if totalResp.Candles[0].O != 1000 || totalResp.Candles[0].H != 1100 || totalResp.Candles[0].L != 900 || totalResp.Candles[0].C != 1050 {
		t.Fatalf("total first = %#v", totalResp.Candles[0])
	}
	if totalResp.Candles[1].O != 1050 || totalResp.Candles[1].H != 1200 || totalResp.Candles[1].L != 1000 || totalResp.Candles[1].C != 1150 {
		t.Fatalf("total second = %#v", totalResp.Candles[1])
	}

	// 其余支持的周期
	for _, interval := range []string{"1s", "15m", "1h", "4h", "1d"} {
		recorder = httptest.NewRecorder()
		request = httptest.NewRequest(http.MethodGet, "/api/kline?metric=total&interval="+interval+"&limit=1", nil)
		server.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("interval=%s status = %d, want 200", interval, recorder.Code)
		}
	}

	// 校验错误参数
	for _, path := range []string{
		"/api/kline?metric=weight&interval=5&symbol=BTCUSDT",
		"/api/kline?metric=weight&interval=30s&symbol=BTCUSDT",
		"/api/kline?metric=weight&interval=1m",
		"/api/kline?metric=unknown&symbol=BTCUSDT",
	} {
		recorder = httptest.NewRecorder()
		request = httptest.NewRequest(http.MethodGet, path, nil)
		server.Handler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", path, recorder.Code)
		}
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/kline", nil)
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", recorder.Code)
	}
}

func TestIndexMethodNotAllowed(t *testing.T) {
	server, _ := newTestServer(t)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/", nil)
	server.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
}
