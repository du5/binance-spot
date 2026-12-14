package live

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"binance-spot/spot"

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

func TestStopStreamIfIdle(t *testing.T) {
	s := New(nil, map[string]float64{"USDT": 100})

	canceled := false
	s.streamCancel = func() { canceled = true }
	s.stopStreamIfIdle()
	if !canceled {
		t.Fatal("stream should be canceled when there are no clients")
	}
	if s.streamCancel != nil {
		t.Fatal("streamCancel should be cleared after stop")
	}

	canceled = false
	s.streamCancel = func() { canceled = true }
	s.clients[&client{}] = struct{}{}
	s.stopStreamIfIdle()
	if canceled {
		t.Fatal("stream should not be canceled while a client is connected")
	}
}
