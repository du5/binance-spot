package spot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/adshao/go-binance/v2"
)

func TestLiquidateAll(t *testing.T) {
	var (
		mu     sync.Mutex
		orders []string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/exchangeInfo":
			fmt.Fprint(w, `{"timezone":"UTC","serverTime":1,"symbols":[
				{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]},
				{"symbol":"ETHUSDT","baseAsset":"ETH","quoteAsset":"USDT","status":"TRADING","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]},
				{"symbol":"DOGEBTC","baseAsset":"DOGE","quoteAsset":"BTC","status":"TRADING","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.00000001"},{"filterType":"LOT_SIZE","minQty":"1","maxQty":"100000","stepSize":"1"},{"filterType":"NOTIONAL","minNotional":"0.0001"}]},
				{"symbol":"SOLUSDT","baseAsset":"SOL","quoteAsset":"USDT","status":"BREAK","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]}
			]}`)
		case "/api/v3/ticker/bookTicker":
			fmt.Fprint(w, `[
				{"symbol":"BTCUSDT","bidPrice":"1","askPrice":"1"},
				{"symbol":"ETHUSDT","bidPrice":"1","askPrice":"1"}
			]`)
		case "/api/v3/depth":
			fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1000000"]]}`)
		case "/api/v3/account":
			fmt.Fprint(w, `{"balances":[
				{"asset":"BTC","free":"2","locked":"0.5"},
				{"asset":"ETH","free":"3","locked":"0"},
				{"asset":"DOGE","free":"1000","locked":"0"},
				{"asset":"SOL","free":"4","locked":"0"},
				{"asset":"USDT","free":"50","locked":"0"},
				{"asset":"XRP","free":"0","locked":"0"}
			]}`)
		case "/api/v3/order":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse order form: %v", err)
				return
			}
			side := r.Form.Get("side")
			symbol := r.Form.Get("symbol")
			quantity := r.Form.Get("quantity")
			mu.Lock()
			orders = append(orders, side+" "+symbol+" "+quantity)
			mu.Unlock()
			fmt.Fprintf(w, `{"symbol":"%s","orderId":1,"status":"FILLED","executedQty":%q,"cummulativeQuoteQty":%q}`, symbol, quantity, quantity)
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}
	opts := RebalanceOptions{MaxSlippage: 0.01, DepthLimit: 100, disableMarketStream: true}

	if err := spotClient.LiquidateAll(context.Background(), opts, true); err != nil {
		t.Fatalf("LiquidateAll dry-run: %v", err)
	}
	mu.Lock()
	if len(orders) != 0 {
		t.Fatalf("dry-run placed orders: %v", orders)
	}
	mu.Unlock()

	if err := spotClient.LiquidateAll(context.Background(), opts, false); err != nil {
		t.Fatalf("LiquidateAll: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"SELL BTCUSDT 2.000", "SELL ETHUSDT 3.000"}
	if len(orders) != len(want) {
		t.Fatalf("orders = %v, want %v", orders, want)
	}
	for index := range want {
		if orders[index] != want[index] {
			t.Fatalf("orders = %v, want %v", orders, want)
		}
	}
}
