package spot

import (
	"context"
	"fmt"
)

// PriceKline 是币安现货价格 K 线, OpenTime 为毫秒级开盘时间。
type PriceKline struct {
	OpenTime               int64
	Open, High, Low, Close float64
}

// Klines 查询指定交易对和周期的历史价格 K 线 (只读 GET /api/v3/klines)。
func (s *Spot) Klines(ctx context.Context, symbol, interval string, startTime, endTime int64, limit int) ([]PriceKline, error) {
	service := s.NewKlinesService().Symbol(symbol).Interval(interval)
	if startTime > 0 {
		service = service.StartTime(startTime)
	}
	if endTime > 0 {
		service = service.EndTime(endTime)
	}
	if limit > 0 {
		service = service.Limit(limit)
	}

	raw, err := service.Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取 %s K 线失败: %w", symbol, err)
	}
	result := make([]PriceKline, 0, len(raw))
	for _, kline := range raw {
		open, err := parsePositiveFloat(kline.Open)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 开盘价失败: %w", symbol, err)
		}
		high, err := parsePositiveFloat(kline.High)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 最高价失败: %w", symbol, err)
		}
		low, err := parsePositiveFloat(kline.Low)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 最低价失败: %w", symbol, err)
		}
		closePrice, err := parsePositiveFloat(kline.Close)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 收盘价失败: %w", symbol, err)
		}
		result = append(result, PriceKline{
			OpenTime: kline.OpenTime,
			Open:     open,
			High:     high,
			Low:      low,
			Close:    closePrice,
		})
	}
	return result, nil
}
