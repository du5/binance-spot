package spot

import (
	"context"
	"fmt"
)

// PriceQuote 是单个交易对的最新买一/卖一价。
type PriceQuote struct {
	Bid float64
	Ask float64
}

// BookTickers 批量查询交易对的买一/卖一价 (只读 GET /api/v3/ticker/bookTicker)。
func (s *Spot) BookTickers(ctx context.Context, symbols []string) (map[string]PriceQuote, error) {
	result := make(map[string]PriceQuote, len(symbols))
	if len(symbols) == 0 {
		return result, nil
	}
	tickers, err := s.NewListBookTickersService().Symbols(symbols...).Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取买一卖一价失败: %w", err)
	}
	for _, ticker := range tickers {
		bid, err := parsePositiveFloat(ticker.BidPrice)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 买一价失败: %w", ticker.Symbol, err)
		}
		ask, err := parsePositiveFloat(ticker.AskPrice)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 卖一价失败: %w", ticker.Symbol, err)
		}
		result[ticker.Symbol] = PriceQuote{Bid: bid, Ask: ask}
	}
	return result, nil
}
