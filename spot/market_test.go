package spot

import (
	"testing"
	"time"

	"github.com/adshao/go-binance/v2"
)

func newTestMarketStream() *marketStream {
	return &marketStream{
		bids:    make(map[string][]binance.Bid),
		asks:    make(map[string][]binance.Ask),
		updated: make(map[string]time.Time),
	}
}

func TestMarketStreamSnapshot(t *testing.T) {
	stream := newTestMarketStream()
	stream.handleEvent(&binance.WsPartialDepthEvent{
		Symbol: "BTCUSDT",
		Bids:   []binance.Bid{{Price: "100", Quantity: "2"}},
		Asks:   []binance.Ask{{Price: "100.5", Quantity: "3"}},
	})

	bid, ask, ok := stream.bestBidAsk("BTCUSDT")
	if !ok || bid != 100 || ask != 100.5 {
		t.Fatalf("bestBidAsk = %v/%v/%v, want 100/100.5/true", bid, ask, ok)
	}

	bids, asks, ok := stream.snapshot("BTCUSDT", time.Second)
	if !ok || len(bids) != 1 || len(asks) != 1 {
		t.Fatalf("snapshot = %d bids/%d asks/%v, want 1/1/true", len(bids), len(asks), ok)
	}

	stream.mu.Lock()
	stream.updated["BTCUSDT"] = time.Now().Add(-time.Minute)
	stream.mu.Unlock()
	if _, _, ok := stream.snapshot("BTCUSDT", time.Second); ok {
		t.Fatal("stale snapshot should be rejected")
	}
}

func TestMarketStreamWaitReady(t *testing.T) {
	stream := newTestMarketStream()
	go func() {
		time.Sleep(50 * time.Millisecond)
		stream.handleEvent(&binance.WsPartialDepthEvent{
			Symbol: "BTCUSDT",
			Bids:   []binance.Bid{{Price: "100", Quantity: "1"}},
			Asks:   []binance.Ask{{Price: "101", Quantity: "1"}},
		})
	}()

	if err := stream.waitReady([]string{"BTCUSDT"}, time.Second); err != nil {
		t.Fatalf("waitReady: %v", err)
	}
}
