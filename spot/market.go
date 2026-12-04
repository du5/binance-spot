package spot

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/adshao/go-binance/v2"
)

const (
	// marketStreamLevels 是部分深度订阅的档位数, Binance 仅支持 5/10/20。
	marketStreamLevels = "20"
	// marketStreamReadyTimeout 是等待所有交易对首份快照的最长时间。
	marketStreamReadyTimeout = 5 * time.Second
	// marketDataMaxAge 超过该时间未更新的快照视为过期, 回退 REST。
	marketDataMaxAge = 3 * time.Second
)

// marketStream 在再平衡期间订阅各交易对的部分深度 (20 档, 100ms),
// 用最新盘口替代 bookTicker / depth 的 REST 轮询。
type marketStream struct {
	mu      sync.Mutex
	bids    map[string][]binance.Bid
	asks    map[string][]binance.Ask
	updated map[string]time.Time

	stopCs    []chan struct{}
	closeOnce sync.Once
}

func startMarketStream(symbols []string) (*marketStream, error) {
	if len(symbols) == 0 {
		return nil, fmt.Errorf("没有需要订阅的交易对")
	}

	stream := &marketStream{
		bids:    make(map[string][]binance.Bid, len(symbols)),
		asks:    make(map[string][]binance.Ask, len(symbols)),
		updated: make(map[string]time.Time, len(symbols)),
	}

	for _, symbol := range symbols {
		_, stopC, err := binance.WsPartialDepthServe100Ms(symbol, marketStreamLevels, stream.handleEvent, func(err error) {
			log.Printf("行情 WebSocket 错误: %v", err)
		})
		if err != nil {
			stream.close()
			return nil, fmt.Errorf("订阅 %s 订单薄失败: %w", symbol, err)
		}
		stream.stopCs = append(stream.stopCs, stopC)
	}
	return stream, nil
}

func (m *marketStream) handleEvent(event *binance.WsPartialDepthEvent) {
	m.mu.Lock()
	m.bids[event.Symbol] = event.Bids
	m.asks[event.Symbol] = event.Asks
	m.updated[event.Symbol] = time.Now()
	m.mu.Unlock()
}

// waitReady 等待所有交易对收到第一份快照。
func (m *marketStream) waitReady(symbols []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		m.mu.Lock()
		missing := 0
		for _, symbol := range symbols {
			if _, ok := m.updated[symbol]; !ok {
				missing++
			}
		}
		m.mu.Unlock()
		if missing == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d 个交易对等待订单薄快照超时", missing)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// snapshot 返回最新订单薄快照; 超过 maxAge 未更新时视为过期。
func (m *marketStream) snapshot(symbol string, maxAge time.Duration) ([]binance.Bid, []binance.Ask, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	updated, ok := m.updated[symbol]
	if !ok || time.Since(updated) > maxAge {
		return nil, nil, false
	}
	bids := append([]binance.Bid(nil), m.bids[symbol]...)
	asks := append([]binance.Ask(nil), m.asks[symbol]...)
	return bids, asks, true
}

func (m *marketStream) bestBidAsk(symbol string) (float64, float64, bool) {
	bids, asks, ok := m.snapshot(symbol, marketDataMaxAge)
	if !ok || len(bids) == 0 || len(asks) == 0 {
		return 0, 0, false
	}
	bid, _, err := parseLevel(bids[0])
	if err != nil {
		return 0, 0, false
	}
	ask, _, err := parseLevel(asks[0])
	if err != nil {
		return 0, 0, false
	}
	return bid, ask, true
}

func (m *marketStream) close() {
	m.closeOnce.Do(func() {
		for _, stopC := range m.stopCs {
			close(stopC)
		}
	})
}
