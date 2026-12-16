package spot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adshao/go-binance/v2"
)

func TestBookTickers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v3/ticker/bookTicker" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[
			{"symbol":"BTCUSDT","bidPrice":"99.5","askPrice":"100.5"},
			{"symbol":"ETHUSDT","bidPrice":"2000","askPrice":"2001"}
		]`)
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	quotes, err := spotClient.BookTickers(context.Background(), []string{"BTCUSDT", "ETHUSDT"})
	if err != nil {
		t.Fatalf("BookTickers: %v", err)
	}
	if got := quotes["BTCUSDT"]; got.Bid != 99.5 || got.Ask != 100.5 {
		t.Fatalf("BTCUSDT quote = %#v", got)
	}
	if got := quotes["ETHUSDT"]; got.Bid != 2000 || got.Ask != 2001 {
		t.Fatalf("ETHUSDT quote = %#v", got)
	}

	empty, err := spotClient.BookTickers(context.Background(), nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty BookTickers = %v, %v", empty, err)
	}
}

func TestReadOnlyClientAllowsBookTickers(t *testing.T) {
	var requestMethod, requestPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestMethod = r.Method
		requestPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"symbol":"BTCUSDT","bidPrice":"99","askPrice":"101"}]`)
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = newReadOnlyHTTPClient(server.Client().Transport)
	spotClient := &Spot{Client: client}

	quotes, err := spotClient.BookTickers(context.Background(), []string{"BTCUSDT"})
	if err != nil {
		t.Fatalf("只读客户端查询盘口失败: %v", err)
	}
	if requestMethod != http.MethodGet || !strings.HasPrefix(requestPath, "/api/v3/ticker/bookTicker") {
		t.Fatalf("request = %s %s", requestMethod, requestPath)
	}
	if quotes["BTCUSDT"].Bid != 99 || quotes["BTCUSDT"].Ask != 101 {
		t.Fatalf("quote = %#v", quotes["BTCUSDT"])
	}
}
