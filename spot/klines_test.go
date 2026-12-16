package spot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adshao/go-binance/v2"
)

func TestKlines(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v3/klines" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("symbol") != "BTCUSDT" || r.URL.Query().Get("interval") != "1s" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[[1700000000000,"100.5","110","90","105","0",1700000000999,"0",0,"0","0","0"]]`)
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = newReadOnlyHTTPClient(server.Client().Transport)
	spotClient := &Spot{Client: client}

	klines, err := spotClient.Klines(context.Background(), "BTCUSDT", "1s", 1700000000000, 1700000000000, 1)
	if err != nil {
		t.Fatalf("Klines: %v", err)
	}
	if len(klines) != 1 {
		t.Fatalf("klines = %d, want 1", len(klines))
	}
	got := klines[0]
	if got.OpenTime != 1700000000000 || got.Open != 100.5 || got.High != 110 || got.Low != 90 || got.Close != 105 {
		t.Fatalf("kline = %#v", got)
	}
}
