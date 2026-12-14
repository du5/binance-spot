package spot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adshao/go-binance/v2"
)

func TestBalances(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/account" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"balances":[
			{"asset":"BTC","free":"1.5","locked":"0.25"},
			{"asset":"USDT","free":"100","locked":"0"}
		]}`)
	}))
	defer server.Close()

	client := binance.NewClient("test", "test")
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()
	spotClient := &Spot{Client: client}

	balances, err := spotClient.Balances(context.Background())
	if err != nil {
		t.Fatalf("Balances: %v", err)
	}
	if balances["BTC"].Free != 1.5 || balances["BTC"].Locked != 0.25 {
		t.Fatalf("BTC balance = %#v", balances["BTC"])
	}
	if balances["USDT"].Free != 100 {
		t.Fatalf("USDT balance = %#v", balances["USDT"])
	}
}
