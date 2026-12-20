package live

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"binance-spot/spot"
	"binance-spot/store"

	"github.com/gorilla/websocket"
)

func TestBuildSnapshot(t *testing.T) {
	now := time.Now().UTC()
	s := &Service{
		ratios: map[string]float64{"BTC": 60, "USDT": 40},
		prices: map[string]priceState{"BTCUSDT": {bid: 99, ask: 101, updatedAt: now}},
		balances: map[string]spot.AssetBalance{
			"BTC":  {Free: 1},
			"USDT": {Free: 30},
		},
		pricesAt:   now,
		balancesAt: now,
	}

	snapshot := s.buildSnapshot()
	if snapshot.TotalValue != 130 {
		t.Fatalf("TotalValue = %v, want 130", snapshot.TotalValue)
	}
	wantDeviation := 100.0/130*100 - 60
	if math.Abs(snapshot.MaxDeviation-wantDeviation) > 1e-9 {
		t.Fatalf("MaxDeviation = %v, want %v", snapshot.MaxDeviation, wantDeviation)
	}
	if len(snapshot.Rows) != 2 || snapshot.Rows[0].Asset != "BTC" || snapshot.Rows[1].Asset != "USDT" {
		t.Fatalf("rows = %#v, want BTC then USDT", snapshot.Rows)
	}
	if snapshot.Rows[0].Price != 100 {
		t.Fatalf("BTC price = %v, want 100", snapshot.Rows[0].Price)
	}
	if math.Abs(snapshot.Rows[0].Deviation-wantDeviation) > 1e-9 {
		t.Fatalf("BTC deviation = %v, want %v", snapshot.Rows[0].Deviation, wantDeviation)
	}
}

type fakeCandleWriter struct {
	upserted         []store.AllocationCandle
	latestTs         int64
	earliest         map[int]int64
	intervalUpserted map[int][]store.AllocationCandle
	meta             map[string]string
}

func (f *fakeCandleWriter) UpsertAllocationCandles(_ context.Context, candles []store.AllocationCandle) error {
	f.upserted = append(f.upserted, candles...)
	return nil
}

func (f *fakeCandleWriter) LatestAllocationCandleTs(context.Context) (int64, error) {
	return f.latestTs, nil
}

func (f *fakeCandleWriter) PruneAllocationCandles(context.Context, time.Time) error {
	return nil
}

func (f *fakeCandleWriter) EarliestAllocationCandleTs(_ context.Context, intervalSec int) (int64, error) {
	return f.earliest[intervalSec], nil
}

func (f *fakeCandleWriter) UpsertIntervalAllocationCandles(_ context.Context, intervalSec int, candles []store.AllocationCandle) error {
	if f.intervalUpserted == nil {
		f.intervalUpserted = make(map[int][]store.AllocationCandle)
	}
	f.intervalUpserted[intervalSec] = append(f.intervalUpserted[intervalSec], candles...)
	return nil
}

func (f *fakeCandleWriter) GetKlineMeta(_ context.Context, key string) (string, error) {
	return f.meta[key], nil
}

func (f *fakeCandleWriter) SetKlineMeta(_ context.Context, key, value string) error {
	if f.meta == nil {
		f.meta = make(map[string]string)
	}
	f.meta[key] = value
	return nil
}

func TestRecordCandles(t *testing.T) {
	s := New(nil, map[string]float64{"BTC": 60, "USDT": 40})
	writer := &fakeCandleWriter{}
	s.SetCandleWriter(writer)

	snapshot := func(price, btcWeight, btcValue float64) *Snapshot {
		return &Snapshot{
			TotalValue: btcValue + 10,
			Rows: []Row{
				{Asset: "BTC", Symbol: "BTCUSDT", Price: price, CurrentWeight: btcWeight, CurrentValue: btcValue, TargetWeight: 60},
				{Asset: "USDT", Symbol: "USDT", Price: 1, CurrentWeight: 100 - btcWeight, CurrentValue: 10, TargetWeight: 40},
			},
		}
	}

	t0 := time.Unix(1000, 0)
	s.recordCandles(snapshot(100, 60, 100), t0)
	s.recordCandles(snapshot(105, 62, 105), t0.Add(500*time.Millisecond))
	if len(writer.upserted) != 0 {
		t.Fatalf("upserted before second boundary = %#v, want none", writer.upserted)
	}

	s.recordCandles(snapshot(102, 61, 102), t0.Add(time.Second))
	if len(writer.upserted) != 3 {
		t.Fatalf("upserted = %d candles, want 3 (BTC, USDT, TOTAL)", len(writer.upserted))
	}

	bySymbol := make(map[string]store.AllocationCandle)
	for _, candle := range writer.upserted {
		bySymbol[candle.Symbol] = candle
	}
	btc, ok := bySymbol["BTCUSDT"]
	if !ok {
		t.Fatalf("missing BTCUSDT candle: %#v", writer.upserted)
	}
	if btc.Ts != 1000 || btc.WeightOpen != 60 || btc.WeightHigh != 62 || btc.WeightLow != 60 || btc.WeightClose != 62 ||
		btc.ValueOpen != 100 || btc.ValueHigh != 105 || btc.ValueLow != 100 || btc.ValueClose != 105 || btc.TargetWeight != 60 {
		t.Fatalf("BTC candle = %#v", btc)
	}
	total, ok := bySymbol[store.TotalAssetSymbol]
	if !ok {
		t.Fatalf("missing TOTAL candle: %#v", writer.upserted)
	}
	if total.Ts != 1000 || total.ValueOpen != 110 || total.ValueHigh != 115 || total.ValueLow != 110 || total.ValueClose != 115 {
		t.Fatalf("TOTAL candle = %#v", total)
	}
}

func TestRecordCandlesSkipsIncompleteQuotes(t *testing.T) {
	s := New(nil, map[string]float64{"BTC": 60, "USDT": 40})
	writer := &fakeCandleWriter{}
	s.SetCandleWriter(writer)

	incomplete := &Snapshot{
		TotalValue: 10,
		Rows: []Row{
			{Asset: "BTC", Symbol: "BTCUSDT", Price: 0, CurrentWeight: 0, CurrentValue: 0, TargetWeight: 60},
			{Asset: "USDT", Symbol: "USDT", Price: 1, CurrentWeight: 100, CurrentValue: 10, TargetWeight: 40},
		},
	}
	complete := &Snapshot{
		TotalValue: 110,
		Rows: []Row{
			{Asset: "BTC", Symbol: "BTCUSDT", Price: 100, CurrentWeight: 100.0 / 110 * 100, CurrentValue: 100, TargetWeight: 60},
			{Asset: "USDT", Symbol: "USDT", Price: 1, CurrentWeight: 10.0 / 110 * 100, CurrentValue: 10, TargetWeight: 40},
		},
	}

	t0 := time.Unix(2000, 0)
	s.recordCandles(incomplete, t0)
	s.recordCandles(complete, t0.Add(time.Second))
	if len(writer.upserted) != 0 {
		t.Fatalf("upserted before second boundary after complete sample = %#v, want none", writer.upserted)
	}
	s.recordCandles(complete, t0.Add(2*time.Second))
	if len(writer.upserted) != 3 {
		t.Fatalf("upserted = %d candles, want 3", len(writer.upserted))
	}
	for _, candle := range writer.upserted {
		if candle.Ts != 2001 {
			t.Fatalf("candle ts = %d, want 2001 (incomplete bucket 2000 should be skipped)", candle.Ts)
		}
	}
	total := writer.upserted[len(writer.upserted)-1]
	if total.Symbol != store.TotalAssetSymbol || total.ValueOpen != 110 {
		t.Fatalf("total candle = %#v, want value 110", total)
	}
}

type fakeQuoteReader struct {
	fakeBalanceReader
	quotes map[string]spot.PriceQuote
}

func (f *fakeQuoteReader) BookTickers(context.Context, []string) (map[string]spot.PriceQuote, error) {
	return f.quotes, nil
}

func TestLoadInitialPrices(t *testing.T) {
	reader := &fakeQuoteReader{
		quotes: map[string]spot.PriceQuote{
			"BTCUSDT": {Bid: 99, Ask: 101},
			"ETHUSDT": {Bid: 1, Ask: 2},
		},
	}
	s := New(reader, map[string]float64{"BTC": 50, "ETH": 50})
	s.prices["ETHUSDT"] = priceState{bid: 10, ask: 11, updatedAt: time.Now()}

	s.loadInitialPrices(context.Background(), []string{"BTCUSDT", "ETHUSDT"})

	if got := s.prices["BTCUSDT"]; got.bid != 99 || got.ask != 101 {
		t.Fatalf("BTCUSDT price = %#v, want bid 99 ask 101", got)
	}
	if got := s.prices["ETHUSDT"]; got.bid != 10 || got.ask != 11 {
		t.Fatalf("ETHUSDT price = %#v, should not overwrite existing quote", got)
	}
}

type fakeBackfillClient struct {
	balances map[string]spot.AssetBalance
	klines   map[string][]spot.PriceKline
	requests []string
}

func (f *fakeBackfillClient) Balances(context.Context) (map[string]spot.AssetBalance, error) {
	return f.balances, nil
}

func (f *fakeBackfillClient) BookTickers(context.Context, []string) (map[string]spot.PriceQuote, error) {
	return map[string]spot.PriceQuote{}, nil
}

func (f *fakeBackfillClient) Klines(_ context.Context, symbol, interval string, startTime, endTime int64, limit int) ([]spot.PriceKline, error) {
	f.requests = append(f.requests, symbol+"@"+interval)
	result := make([]spot.PriceKline, 0, len(f.klines[symbol]))
	for _, kline := range f.klines[symbol] {
		if kline.OpenTime >= startTime && kline.OpenTime <= endTime {
			result = append(result, kline)
		}
	}
	return result, nil
}

func TestFillGapBackfillsAllocationCandles(t *testing.T) {
	client := &fakeBackfillClient{
		balances: map[string]spot.AssetBalance{
			"BTC":  {Free: 1},
			"USDT": {Free: 40},
		},
		klines: map[string][]spot.PriceKline{
			"BTCUSDT": {
				{OpenTime: 1001000, Open: 100, High: 110, Low: 90, Close: 105},
				{OpenTime: 1002000, Open: 105, High: 106, Low: 104, Close: 106},
			},
		},
	}
	s := New(client, map[string]float64{"BTC": 60, "USDT": 40})
	writer := &fakeCandleWriter{}
	s.SetCandleWriter(writer)

	written, err := s.fillGap(context.Background(), 1001, 1002)
	if err != nil {
		t.Fatalf("fillGap: %v", err)
	}
	if written != 6 || len(writer.upserted) != 6 {
		t.Fatalf("written = %d, upserted = %d, want 6", written, len(writer.upserted))
	}
	if len(client.requests) != 1 || client.requests[0] != "BTCUSDT@1s" {
		t.Fatalf("kline requests = %v, want [BTCUSDT@1s]", client.requests)
	}

	byKey := make(map[string]store.AllocationCandle)
	for _, candle := range writer.upserted {
		byKey[candle.Symbol+"@"+strconv.FormatInt(candle.Ts, 10)] = candle
	}
	btc, ok := byKey["BTCUSDT@1001"]
	if !ok {
		t.Fatalf("missing BTCUSDT@1001 in %#v", writer.upserted)
	}
	if btc.ValueOpen != 100 || btc.ValueHigh != 110 || btc.ValueLow != 90 || btc.ValueClose != 105 {
		t.Fatalf("BTC value = %#v", btc)
	}
	wantWeightOpen := 100.0 / 140 * 100
	wantWeightHigh := 110.0 / 150 * 100
	wantWeightLow := 90.0 / 130 * 100
	wantWeightClose := 105.0 / 145 * 100
	if math.Abs(btc.WeightOpen-wantWeightOpen) > 1e-9 ||
		math.Abs(btc.WeightHigh-wantWeightHigh) > 1e-9 ||
		math.Abs(btc.WeightLow-wantWeightLow) > 1e-9 ||
		math.Abs(btc.WeightClose-wantWeightClose) > 1e-9 ||
		btc.TargetWeight != 60 {
		t.Fatalf("BTC weight = %#v, want %.6f/%.6f/%.6f/%.6f target 60",
			btc, wantWeightOpen, wantWeightHigh, wantWeightLow, wantWeightClose)
	}
	total, ok := byKey["__TOTAL__@1001"]
	if !ok {
		t.Fatalf("missing TOTAL@1001 in %#v", writer.upserted)
	}
	if total.ValueOpen != 140 || total.ValueHigh != 150 || total.ValueLow != 130 || total.ValueClose != 145 {
		t.Fatalf("TOTAL@1001 = %#v", total)
	}
	total1002, ok := byKey["__TOTAL__@1002"]
	if !ok || total1002.ValueClose != 146 || total1002.ValueOpen != 145 {
		t.Fatalf("TOTAL@1002 = %#v, ok=%v", total1002, ok)
	}
	usdt, ok := byKey["USDT@1001"]
	if !ok || usdt.ValueOpen != 40 || usdt.TargetWeight != 40 {
		t.Fatalf("USDT@1001 = %#v, ok=%v", usdt, ok)
	}
}

func TestBuildGapCandlesSkipsMissingQuotes(t *testing.T) {
	assets := []backfillAsset{{asset: "BTC", symbol: "BTCUSDT", quantity: 1, targetWeight: 100}}
	klines := map[string]map[int64]spot.PriceKline{
		"BTCUSDT": {
			1001: {OpenTime: 1001000, Open: 100, High: 101, Low: 99, Close: 100},
		},
	}
	candles := buildGapCandles(assets, klines, 1001, 1002)
	if len(candles) != 2 {
		t.Fatalf("candles = %d, want 2 (only ts 1001)", len(candles))
	}
	for _, candle := range candles {
		if candle.Ts != 1001 {
			t.Fatalf("candle ts = %d, want 1001", candle.Ts)
		}
	}
}

func TestBuildSnapshotWaitsForBalances(t *testing.T) {
	s := &Service{
		ratios:   map[string]float64{"BTC": 100},
		prices:   map[string]priceState{"BTCUSDT": {bid: 100, ask: 100, updatedAt: time.Now()}},
		balances: map[string]spot.AssetBalance{"BTC": {Free: 1}},
	}
	if rows := s.buildSnapshot().Rows; len(rows) != 0 {
		t.Fatalf("rows = %d, want 0 before balances load", len(rows))
	}
}

func TestCryptoPriceSymbols(t *testing.T) {
	s := New(nil, map[string]float64{"ETH": 10, "BTC": 20, "USDT": 70})
	got := strings.Join(s.cryptoPriceSymbols(), ",")
	if got != "BTCUSDT,ETHUSDT" {
		t.Fatalf("symbols = %q, want BTCUSDT,ETHUSDT", got)
	}
}

func TestServeWSBroadcastsSharedSnapshot(t *testing.T) {
	s := New(nil, map[string]float64{"USDT": 100})
	server := httptest.NewServer(http.HandlerFunc(s.ServeWS))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	dial := func() *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		return conn
	}
	readMessage := func(conn *websocket.Conn) wsMessage {
		t.Helper()
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var message wsMessage
		if err := json.Unmarshal(data, &message); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return message
	}

	client1 := dial()
	defer client1.Close()
	client2 := dial()
	defer client2.Close()

	readMessage(client1) // 初始快照（尚无余额）
	readMessage(client2)

	s.mu.Lock()
	s.balances = map[string]spot.AssetBalance{"USDT": {Free: 100}}
	s.balancesAt = time.Now().UTC()
	s.mu.Unlock()

	s.publish()

	message1 := readMessage(client1)
	message2 := readMessage(client2)
	if message1.Type != "allocation" || message1.Data == nil || len(message1.Data.Rows) != 1 {
		t.Fatalf("message1 = %#v", message1)
	}
	if message1.Data.Rows[0].Asset != "USDT" || message1.Data.Rows[0].CurrentWeight != 100 {
		t.Fatalf("row = %#v", message1.Data.Rows[0])
	}
	if message2.Data == nil || len(message2.Data.Rows) != 1 || message2.Data.TotalValue != message1.Data.TotalValue {
		t.Fatalf("message2 = %#v", message2)
	}
}

type fakeBalanceReader struct {
	balances map[string]spot.AssetBalance
}

func (f *fakeBalanceReader) Balances(context.Context) (map[string]spot.AssetBalance, error) {
	return f.balances, nil
}

func TestStreamStaysActiveWithoutClients(t *testing.T) {
	s := New(&fakeBalanceReader{balances: map[string]spot.AssetBalance{"USDT": {Free: 100}}}, map[string]float64{"USDT": 100})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	s.clientsMu.Lock()
	started := s.streamCancel != nil
	clientCount := len(s.clients)
	s.clientsMu.Unlock()
	if !started {
		t.Fatal("stream should start on Start even without any clients")
	}
	if clientCount != 0 {
		t.Fatalf("clients = %d, want 0", clientCount)
	}

	server := httptest.NewServer(http.HandlerFunc(s.ServeWS))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	s.clientsMu.Lock()
	reused := s.streamCancel != nil && len(s.clients) == 1
	s.clientsMu.Unlock()
	if !reused {
		t.Fatal("前端连接应复用已有的共享订阅")
	}
	conn.Close()

	deadline := time.Now().Add(time.Second)
	for {
		s.clientsMu.Lock()
		n := len(s.clients)
		stillRunning := s.streamCancel != nil
		s.clientsMu.Unlock()
		if n == 0 && stillRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("最后一个前端断开后订阅应保持运行")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type fakeHistoryClient struct {
	balances map[string]spot.AssetBalance
	klines   map[string][]spot.PriceKline
	requests []string
}

func (f *fakeHistoryClient) Balances(context.Context) (map[string]spot.AssetBalance, error) {
	return f.balances, nil
}

func (f *fakeHistoryClient) Klines(_ context.Context, symbol, interval string, startTime, endTime int64, limit int) ([]spot.PriceKline, error) {
	f.requests = append(f.requests, symbol+"@"+interval)
	rows := f.klines[symbol+"@"+interval]
	result := make([]spot.PriceKline, 0, len(rows))
	for _, kline := range rows {
		if kline.OpenTime >= startTime && kline.OpenTime <= endTime {
			result = append(result, kline)
			if len(result) == limit {
				break
			}
		}
	}
	return result, nil
}

func TestBackfillHistoricalCandles(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	anchor1s := now.Add(-2 * 24 * time.Hour).Unix()
	earliest4h := anchor1s
	earliest1d := anchor1s

	client := &fakeHistoryClient{
		balances: map[string]spot.AssetBalance{
			"BTC":  {Free: 1},
			"USDT": {Free: 40},
		},
		klines: map[string][]spot.PriceKline{
			"BTCUSDT@4h": {
				{OpenTime: (earliest4h - 14400) * 1000, Open: 100, High: 110, Low: 90, Close: 105},
				{OpenTime: (earliest4h - 28800) * 1000, Open: 105, High: 115, Low: 95, Close: 110},
			},
			"BTCUSDT@1d": {
				{OpenTime: (earliest1d - 86400) * 1000, Open: 200, High: 220, Low: 180, Close: 210},
			},
		},
	}
	s := New(client, map[string]float64{"BTC": 60, "USDT": 40})
	writer := &fakeCandleWriter{
		earliest: map[int]int64{1: anchor1s},
	}
	s.SetCandleWriter(writer)

	s.backfillHistoricalCandles(context.Background(), now)

	if got := writer.meta["allocation_history_backfill_v1_4h"]; got != "1" {
		t.Fatalf("4h meta = %q, want 1", got)
	}
	if got := writer.meta["allocation_history_backfill_v1_1d"]; got != "1" {
		t.Fatalf("1d meta = %q, want 1", got)
	}

	rows4h := writer.intervalUpserted[14400]
	if len(rows4h) != 6 {
		t.Fatalf("4h rows = %d, want 6 (2 buckets × 3 symbols): %#v", len(rows4h), rows4h)
	}
	byKey4h := make(map[string]store.AllocationCandle)
	for _, row := range rows4h {
		byKey4h[row.Symbol+"@"+strconv.FormatInt(row.Ts, 10)] = row
	}
	btc, ok := byKey4h["BTCUSDT@"+strconv.FormatInt(earliest4h-14400, 10)]
	if !ok {
		t.Fatalf("missing BTC 4h candle: %#v", rows4h)
	}
	if btc.ValueOpen != 100 || btc.ValueHigh != 110 || btc.ValueLow != 90 || btc.ValueClose != 105 || btc.TargetWeight != 60 {
		t.Fatalf("BTC 4h candle = %#v", btc)
	}
	wantWeightOpen := 100.0 / 140 * 100
	wantWeightHigh := 110.0 / 150 * 100
	wantWeightLow := 90.0 / 130 * 100
	wantWeightClose := 105.0 / 145 * 100
	if math.Abs(btc.WeightOpen-wantWeightOpen) > 1e-9 ||
		math.Abs(btc.WeightHigh-wantWeightHigh) > 1e-9 ||
		math.Abs(btc.WeightLow-wantWeightLow) > 1e-9 ||
		math.Abs(btc.WeightClose-wantWeightClose) > 1e-9 {
		t.Fatalf("BTC 4h weight = %#v, want %.6f/%.6f/%.6f/%.6f",
			btc, wantWeightOpen, wantWeightHigh, wantWeightLow, wantWeightClose)
	}
	total, ok := byKey4h["__TOTAL__@"+strconv.FormatInt(earliest4h-14400, 10)]
	if !ok {
		t.Fatalf("missing TOTAL 4h candle: %#v", rows4h)
	}
	if total.ValueOpen != 140 || total.ValueHigh != 150 || total.ValueLow != 130 || total.ValueClose != 145 {
		t.Fatalf("TOTAL 4h candle = %#v", total)
	}

	rows1d := writer.intervalUpserted[86400]
	if len(rows1d) != 3 {
		t.Fatalf("1d rows = %d, want 3 (1 bucket × 3 symbols): %#v", len(rows1d), rows1d)
	}
	byKey1d := make(map[string]store.AllocationCandle)
	for _, row := range rows1d {
		byKey1d[row.Symbol+"@"+strconv.FormatInt(row.Ts, 10)] = row
	}
	total1d, ok := byKey1d["__TOTAL__@"+strconv.FormatInt(earliest1d-86400, 10)]
	if !ok || total1d.ValueOpen != 240 || total1d.ValueHigh != 260 || total1d.ValueLow != 220 || total1d.ValueClose != 250 {
		t.Fatalf("TOTAL 1d candle = %#v, ok=%v", total1d, ok)
	}

	// 已完成回填后再次执行不应重复请求和写入。
	requestCount := len(client.requests)
	rowCount4h := len(writer.intervalUpserted[14400])
	s.backfillHistoricalCandles(context.Background(), now)
	if len(client.requests) != requestCount || len(writer.intervalUpserted[14400]) != rowCount4h {
		t.Fatalf("second backfill should be skipped: requests %d -> %d, rows %d -> %d",
			requestCount, len(client.requests), rowCount4h, len(writer.intervalUpserted[14400]))
	}
}
