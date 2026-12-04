package spot

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/adshao/go-binance/v2"
)

func TestBuildPlans(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BNB", symbol: "BNBUSDT", ratio: 15, free: 30, bid: 1, ask: 1},
			{asset: "SOL", symbol: "SOLUSDT", ratio: 15, free: 10, bid: 1, ask: 1},
			{asset: "BTC", symbol: "BTCUSDT", ratio: 35, free: 30, bid: 1, ask: 1},
			{asset: "ETH", symbol: "ETHUSDT", ratio: 25, free: 20, bid: 1, ask: 1},
		},
	}

	sells, buys, total, targetUsdtValue, weightTotal := buildPlans(snapshot)
	if total != 90 {
		t.Fatalf("total = %v, want 90", total)
	}
	if targetUsdtValue != 0 {
		t.Fatalf("targetUsdtValue = %v, want 0 when USDT is not configured", targetUsdtValue)
	}
	if weightTotal != 90 {
		t.Fatalf("weightTotal = %v, want 90", weightTotal)
	}
	if len(sells) != 1 || sells[0].position.asset != "BNB" || sells[0].quoteAmount != 15 {
		t.Fatalf("sells = %#v, want only BNB 15", sells)
	}
	wantBuys := map[string]float64{"SOL": 5, "BTC": 5, "ETH": 5}
	if len(buys) != len(wantBuys) {
		t.Fatalf("buy count = %d, want %d", len(buys), len(wantBuys))
	}
	for _, buy := range buys {
		if buy.quoteAmount != wantBuys[buy.position.asset] {
			t.Errorf("buy %s = %v, want %v", buy.position.asset, buy.quoteAmount, wantBuys[buy.position.asset])
		}
	}
}

func TestBuildPlansIncludesUSDT(t *testing.T) {
	snapshot := &portfolioSnapshot{
		positions: []*assetPosition{
			{asset: "BTC", symbol: "BTCUSDT", ratio: 40, free: 30, bid: 1, ask: 1},
		},
		usdtFree:  70,
		usdtRatio: 60,
	}

	sells, buys, total, targetUsdtValue, weightTotal := buildPlans(snapshot)
	if total != 100 || weightTotal != 100 || targetUsdtValue != 60 {
		t.Fatalf("total/weight/targetUsdt = %v/%v/%v, want 100/100/60", total, weightTotal, targetUsdtValue)
	}
	if len(sells) != 0 {
		t.Fatalf("sells = %#v, want none when USDT is overweight", sells)
	}
	if len(buys) != 1 || buys[0].position.asset != "BTC" || buys[0].quoteAmount != 10 {
		t.Fatalf("buys = %#v, want BTC 10 funded by excess USDT", buys)
	}
}

func TestSellableAtPriceCapsQuantity(t *testing.T) {
	bids := []binance.Bid{
		{Price: "100", Quantity: "1"},
		{Price: "99.9", Quantity: "1"},
		{Price: "98.9", Quantity: "10"}, // 低于限价
	}

	quantity, quote, err := sellableAtPrice(bids, 99, 5)
	if err != nil {
		t.Fatalf("sellableAtPrice: %v", err)
	}
	if math.Abs(quantity-2) > 1e-12 {
		t.Errorf("quantity = %v, want 2", quantity)
	}
	if math.Abs(quote-199.9) > 1e-9 {
		t.Errorf("quote = %v, want 199.9", quote)
	}
}

func TestBuyableAtPriceCapsAmount(t *testing.T) {
	asks := []binance.Ask{
		{Price: "100", Quantity: "1"},
		{Price: "100.5", Quantity: "1"},
		{Price: "102", Quantity: "10"}, // 高于限价
	}

	quantity, quote, err := buyableAtPrice(asks, 101, 500)
	if err != nil {
		t.Fatalf("buyableAtPrice: %v", err)
	}
	if math.Abs(quantity-2) > 1e-12 {
		t.Errorf("quantity = %v, want 2", quantity)
	}
	if math.Abs(quote-200.5) > 1e-9 {
		t.Errorf("quote = %v, want 200.5", quote)
	}
}

func TestRebalanceSellsBeforeBuying(t *testing.T) {
	var (
		mu     sync.Mutex
		orders []string
		sold   bool
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/exchangeInfo":
			fmt.Fprint(w, `{"timezone":"UTC","serverTime":1,"symbols":[
				{"symbol":"BNBUSDT","baseAsset":"BNB","quoteAsset":"USDT","quoteAssetPrecision":8,"quoteOrderQtyMarketAllowed":true,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]},
				{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","quoteAssetPrecision":8,"quoteOrderQtyMarketAllowed":true,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]},
				{"symbol":"ETHUSDT","baseAsset":"ETH","quoteAsset":"USDT","quoteAssetPrecision":8,"quoteOrderQtyMarketAllowed":true,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]},
				{"symbol":"SOLUSDT","baseAsset":"SOL","quoteAsset":"USDT","quoteAssetPrecision":8,"quoteOrderQtyMarketAllowed":true,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]}
			]}`)
		case "/api/v3/ticker/bookTicker":
			fmt.Fprint(w, `[
				{"symbol":"BNBUSDT","bidPrice":"1","askPrice":"1"},
				{"symbol":"BTCUSDT","bidPrice":"1","askPrice":"1"},
				{"symbol":"ETHUSDT","bidPrice":"1","askPrice":"1"},
				{"symbol":"SOLUSDT","bidPrice":"1","askPrice":"1"}
			]`)
		case "/api/v3/depth":
			fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1000000"]]}`)
		case "/api/v3/account":
			mu.Lock()
			usdt := "100"
			if sold {
				usdt = "115"
			}
			mu.Unlock()
			fmt.Fprintf(w, `{"balances":[
				{"asset":"BNB","free":"30","locked":"0"},
				{"asset":"BTC","free":"30","locked":"0"},
				{"asset":"ETH","free":"20","locked":"0"},
				{"asset":"SOL","free":"10","locked":"0"},
				{"asset":"DOGE","free":"1000000","locked":"0"},
				{"asset":"USDT","free":"%s","locked":"0"}
			]}`, usdt)
		case "/api/v3/order":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse order form: %v", err)
				return
			}
			side := r.Form.Get("side")
			symbol := r.Form.Get("symbol")
			if got := r.Form.Get("type"); got != string(binance.OrderTypeLimit) {
				t.Errorf("order type = %q, want LIMIT", got)
			}
			if got := r.Form.Get("timeInForce"); got != string(binance.TimeInForceTypeIOC) {
				t.Errorf("timeInForce = %q, want IOC", got)
			}
			if r.Form.Get("price") == "" {
				t.Error("limit order is missing price")
			}
			executed := r.Form.Get("quantity")
			if executed == "" {
				executed = "0"
			}
			quote := executed
			mu.Lock()
			orders = append(orders, side+" "+symbol)
			if side == string(binance.SideTypeSell) {
				sold = true
			}
			mu.Unlock()
			fmt.Fprintf(w, `{"symbol":"%s","orderId":1,"status":"FILLED","executedQty":%q,"cummulativeQuoteQty":%q}`, symbol, executed, quote)
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	err := spotClient.Rebalance(context.Background(), map[string]float64{
		"BNB": 15,
		"SOL": 15,
		"BTC": 35,
		"ETH": 25,
	}, RebalanceOptions{MaxSlippage: 0.01, DepthLimit: 100, disableMarketStream: true})
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(orders) != 4 {
		t.Fatalf("orders = %v, want one sell followed by three buys", orders)
	}
	if orders[0] != "SELL BNBUSDT" {
		t.Fatalf("first order = %q, want SELL BNBUSDT", orders[0])
	}
	for _, order := range orders[1:] {
		if !strings.HasPrefix(order, "BUY ") {
			t.Fatalf("orders = %v, found non-buy after sell phase", orders)
		}
		if strings.Contains(order, "DOGE") {
			t.Fatalf("orders = %v, unconfigured DOGE should be ignored", orders)
		}
	}
}

func TestExecuteSellContinuesAfterTruncation(t *testing.T) {
	var (
		mu         sync.Mutex
		quantities []string
		depthCalls int
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/depth":
			mu.Lock()
			depthCalls++
			call := depthCalls
			mu.Unlock()
			if call == 1 {
				// 1% 滑点范围内只有 1 个币, 0.98 超出范围
				fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1"],["0.98","100"]],"asks":[["1","1000000"]]}`)
				return
			}
			fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1000000"]]}`)
		case "/api/v3/order":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse order form: %v", err)
				return
			}
			quantity := r.Form.Get("quantity")
			mu.Lock()
			quantities = append(quantities, quantity)
			mu.Unlock()
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","orderId":1,"status":"FILLED","executedQty":%q,"cummulativeQuoteQty":"1"}`, quantity)
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	position := &assetPosition{
		asset: "BTC", symbol: "BTCUSDT",
		free: 15, bid: 1, ask: 1,
		stepSize: 0.001, minQty: 0.001, minNotional: 0.5, qtyPrecision: 3,
		tickSize: 0.001, pricePrecision: 3,
	}
	spotClient.executeSell(context.Background(), tradePlan{position: position, quoteAmount: 15}, RebalanceOptions{MaxSlippage: 0.01, DepthLimit: 100}, nil, nil)

	mu.Lock()
	defer mu.Unlock()
	if len(quantities) != 2 {
		t.Fatalf("order quantities = %v, want two sell rounds", quantities)
	}
	if quantities[0] != "1.000" || quantities[1] != "14.000" {
		t.Fatalf("order quantities = %v, want [1.000 14.000]", quantities)
	}
}

func TestExecuteBuyContinuesAfterTruncation(t *testing.T) {
	var (
		mu         sync.Mutex
		quantities []string
		depthCalls int
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/depth":
			mu.Lock()
			depthCalls++
			call := depthCalls
			mu.Unlock()
			if call == 1 {
				// 1% 滑点范围内只有 1 USDT 的卖盘, 1.02 超出范围
				fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1"],["1.02","100"]]}`)
				return
			}
			fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1000000"]]}`)
		case "/api/v3/order":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse order form: %v", err)
				return
			}
			quantity := r.Form.Get("quantity")
			mu.Lock()
			quantities = append(quantities, quantity)
			mu.Unlock()
			// 假设按最佳卖价 1 成交, 成交额等于数量
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","orderId":1,"status":"FILLED","executedQty":%q,"cummulativeQuoteQty":%q}`, quantity, quantity)
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	position := &assetPosition{
		asset: "BTC", symbol: "BTCUSDT",
		stepSize: 0.001, minQty: 0.001, minNotional: 1, qtyPrecision: 3,
		tickSize: 0.001, pricePrecision: 3,
	}
	spotClient.executeBuy(context.Background(), position, 15, RebalanceOptions{MaxSlippage: 0.01, DepthLimit: 100}, nil, nil)

	mu.Lock()
	defer mu.Unlock()
	if len(quantities) != 2 {
		t.Fatalf("order quantities = %v, want two buy rounds", quantities)
	}
	if quantities[0] != "1.000" || quantities[1] != "13.861" {
		t.Fatalf("order quantities = %v, want [1.000 13.861]", quantities)
	}
}

func TestRebalanceSpendsExcessUSDT(t *testing.T) {
	var (
		mu       sync.Mutex
		orders   []string
		quantity string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/exchangeInfo":
			fmt.Fprint(w, `{"timezone":"UTC","serverTime":1,"symbols":[
				{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","quoteAssetPrecision":8,"quoteOrderQtyMarketAllowed":true,"filters":[{"filterType":"PRICE_FILTER","tickSize":"0.001"},{"filterType":"LOT_SIZE","minQty":"0.001","maxQty":"100000","stepSize":"0.001"},{"filterType":"NOTIONAL","minNotional":"1"}]}
			]}`)
		case "/api/v3/ticker/bookTicker":
			fmt.Fprint(w, `[{"symbol":"BTCUSDT","bidPrice":"1","askPrice":"1"}]`)
		case "/api/v3/depth":
			fmt.Fprint(w, `{"lastUpdateId":1,"bids":[["1","1000000"]],"asks":[["1","1000000"]]}`)
		case "/api/v3/account":
			fmt.Fprint(w, `{"balances":[
				{"asset":"BTC","free":"30","locked":"0"},
				{"asset":"USDT","free":"70","locked":"0"}
			]}`)
		case "/api/v3/order":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse order form: %v", err)
				return
			}
			mu.Lock()
			orders = append(orders, r.Form.Get("side")+" "+r.Form.Get("symbol"))
			quantity = r.Form.Get("quantity")
			mu.Unlock()
			fmt.Fprintf(w, `{"symbol":"%s","orderId":1,"status":"FILLED","executedQty":%q,"cummulativeQuoteQty":%q}`, r.Form.Get("symbol"), quantity, quantity)
		default:
			http.Error(w, "unexpected endpoint", http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	err := spotClient.Rebalance(context.Background(), map[string]float64{
		"BTC":  40,
		"USDT": 60,
	}, RebalanceOptions{MaxSlippage: 0.01, DepthLimit: 100, disableMarketStream: true})
	if err != nil {
		t.Fatalf("Rebalance: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(orders) != 1 || orders[0] != "BUY BTCUSDT" {
		t.Fatalf("orders = %v, want only BUY BTCUSDT", orders)
	}
	if quantity != "9.900" {
		t.Fatalf("quantity = %q, want 9.900", quantity)
	}
}
