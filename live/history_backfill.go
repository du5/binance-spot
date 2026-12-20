package live

import (
	"context"
	"log"
	"time"

	"binance-spot/spot"
	"binance-spot/store"
)

const (
	// historicalBackfillWindow 是历史 4h/1d K 线最多回填的时间范围。
	historicalBackfillWindow = 365 * 24 * time.Hour
	historicalKlineLimit     = 1000
)

type historicalBackfillInterval struct {
	name            string
	intervalSec     int64
	binanceInterval string
}

var historicalBackfillIntervals = []historicalBackfillInterval{
	{name: "4h", intervalSec: 14400, binanceInterval: "4h"},
	{name: "1d", intervalSec: 86400, binanceInterval: "1d"},
}

// backfillHistoricalCandles 用币安历史 4h/1d 价格 K 线和当前持仓数量补全已落库数据之前的历史资产 K 线。
// 任一拍缺少已持仓资产价格时跳过该拍; 每个周期完成后在 kline_meta 写标记避免重复回填。
func (s *Service) backfillHistoricalCandles(ctx context.Context, now time.Time) {
	if ctx.Err() != nil || s.client == nil {
		return
	}
	reader, ok := s.client.(KlineReader)
	if !ok {
		return
	}
	s.candleMu.Lock()
	writer := s.candleWriter
	s.candleMu.Unlock()
	if writer == nil {
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	balances, err := s.client.Balances(reqCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("历史 K 线回填获取账户余额失败: %v", err)
		}
		return
	}
	assets := s.buildBackfillAssets(balances)
	if len(assets) == 0 {
		return
	}

	for _, spec := range historicalBackfillIntervals {
		if ctx.Err() != nil {
			return
		}
		metaKey := "allocation_history_backfill_v1_" + spec.name

		metaCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		done, err := writer.GetKlineMeta(metaCtx, metaKey)
		cancel()
		if err != nil {
			log.Printf("读取历史 K 线 %s 回填标记失败: %v", spec.name, err)
			continue
		}
		if done == "1" {
			continue
		}

		anchorCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		anchor, err := writer.EarliestAllocationCandleTs(anchorCtx, 1)
		cancel()
		if err != nil {
			log.Printf("读取历史 K 线 %s 1 秒数据起点失败: %v", spec.name, err)
			continue
		}

		windowStart := (now.Add(-historicalBackfillWindow).Unix() / spec.intervalSec) * spec.intervalSec
		endBucket := (now.Unix() / spec.intervalSec) * spec.intervalSec
		if anchor > 0 {
			// 只补 1 秒精细数据开始之前的周期, 避免覆盖由 1 秒数据聚合出的结果。
			endBucket = (anchor / spec.intervalSec) * spec.intervalSec
		}
		if endBucket <= windowStart {
			log.Printf("历史 K 线 %s 已有足够历史数据, 跳过回填", spec.name)
			markCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := writer.SetKlineMeta(markCtx, metaKey, "1")
			cancel()
			if err != nil {
				log.Printf("保存历史 K 线 %s 标记失败: %v", spec.name, err)
			}
			continue
		}

		startMs := windowStart * 1000
		endMs := endBucket*1000 - 1
		klinesBySymbol := make(map[string]map[int64]spot.PriceKline, len(assets))
		failed := false
		for _, asset := range assets {
			if asset.quote || asset.quantity <= 0 {
				continue
			}
			byTs, err := fetchHistoricalKlines(ctx, reader, asset.symbol, spec.binanceInterval, startMs, endMs, spec.intervalSec)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("历史 K 线 %s 获取 %s 失败: %v", spec.name, asset.symbol, err)
				}
				failed = true
				break
			}
			klinesBySymbol[asset.symbol] = byTs
		}
		if failed {
			continue
		}

		candles := buildHistoricalAllocationCandles(assets, klinesBySymbol, spec.intervalSec, windowStart, endBucket)
		if len(candles) == 0 {
			log.Printf("历史 K 线 %s 没有可回填的数据 (%d - %d)", spec.name, windowStart, endBucket)
			continue
		}

		writeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err = writer.UpsertIntervalAllocationCandles(writeCtx, int(spec.intervalSec), candles)
		cancel()
		if err != nil {
			log.Printf("写入历史 K 线 %s 失败: %v", spec.name, err)
			continue
		}

		markCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = writer.SetKlineMeta(markCtx, metaKey, "1")
		cancel()
		if err != nil {
			log.Printf("保存历史 K 线 %s 标记失败: %v", spec.name, err)
			continue
		}
		log.Printf("历史 K 线 %s 回填完成: %d 行 (%d - %d)",
			spec.name, len(candles), windowStart, endBucket-spec.intervalSec)
	}
}

func fetchHistoricalKlines(ctx context.Context, reader KlineReader, symbol, interval string, startMs, endMs, intervalSec int64) (map[int64]spot.PriceKline, error) {
	byTs := make(map[int64]spot.PriceKline)
	stepMs := intervalSec * 1000
	cursor := startMs
	for cursor <= endMs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reqCtx, cancel := context.WithTimeout(ctx, backfillRequestTimeout)
		klines, err := reader.Klines(reqCtx, symbol, interval, cursor, endMs, historicalKlineLimit)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(klines) == 0 {
			break
		}
		var lastOpen int64
		for _, kline := range klines {
			if kline.OpenTime > lastOpen {
				lastOpen = kline.OpenTime
			}
			if kline.OpenTime < startMs || kline.OpenTime > endMs {
				continue
			}
			if kline.Open <= 0 || kline.High <= 0 || kline.Low <= 0 || kline.Close <= 0 {
				continue
			}
			byTs[kline.OpenTime/1000] = kline
		}
		if lastOpen < cursor {
			break
		}
		next := lastOpen + stepMs
		if next > endMs || next <= cursor {
			break
		}
		if len(klines) < historicalKlineLimit {
			break
		}
		cursor = next
	}
	return byTs, nil
}

// buildHistoricalAllocationCandles 用历史价格 K 线 OHLC 和当前持仓数量还原 4h/1d 资产 K 线。
func buildHistoricalAllocationCandles(assets []backfillAsset, klinesBySymbol map[string]map[int64]spot.PriceKline, intervalSec, startBucket, endBucketExclusive int64) []store.AllocationCandle {
	if intervalSec <= 0 || endBucketExclusive <= startBucket || len(assets) == 0 {
		return nil
	}
	bucketCount := int((endBucketExclusive - startBucket) / intervalSec)
	candles := make([]store.AllocationCandle, 0, bucketCount*(len(assets)+1))
	open := make([]float64, len(assets))
	high := make([]float64, len(assets))
	low := make([]float64, len(assets))
	closePrice := make([]float64, len(assets))

	for ts := startBucket; ts < endBucketExclusive; ts += intervalSec {
		valid := true
		var totalOpen, totalHigh, totalLow, totalClose float64
		for i, asset := range assets {
			if asset.quote {
				open[i], high[i], low[i], closePrice[i] = asset.quantity, asset.quantity, asset.quantity, asset.quantity
			} else if asset.quantity > 0 {
				kline, ok := klinesBySymbol[asset.symbol][ts]
				if !ok {
					valid = false
					break
				}
				open[i] = asset.quantity * kline.Open
				high[i] = asset.quantity * kline.High
				low[i] = asset.quantity * kline.Low
				closePrice[i] = asset.quantity * kline.Close
			} else {
				open[i], high[i], low[i], closePrice[i] = 0, 0, 0, 0
			}
			totalOpen += open[i]
			totalHigh += high[i]
			totalLow += low[i]
			totalClose += closePrice[i]
		}
		if !valid {
			continue
		}

		for i, asset := range assets {
			var weightOpen, weightClose, weightHigh, weightLow float64
			if totalOpen > 0 {
				weightOpen = open[i] / totalOpen * 100
			}
			if totalClose > 0 {
				weightClose = closePrice[i] / totalClose * 100
			}
			weightHigh = max(weightOpen, weightClose)
			if totalHigh > 0 {
				weightHigh = max(weightHigh, high[i]/totalHigh*100)
			}
			weightLow = min(weightOpen, weightClose)
			if totalLow > 0 {
				weightLow = min(weightLow, low[i]/totalLow*100)
			}
			candles = append(candles, store.AllocationCandle{
				Symbol:       asset.symbol,
				Ts:           ts,
				WeightOpen:   weightOpen,
				WeightHigh:   weightHigh,
				WeightLow:    weightLow,
				WeightClose:  weightClose,
				ValueOpen:    open[i],
				ValueHigh:    high[i],
				ValueLow:     low[i],
				ValueClose:   closePrice[i],
				TargetWeight: asset.targetWeight,
			})
		}
		if totalOpen > 0 || totalHigh > 0 || totalLow > 0 || totalClose > 0 {
			candles = append(candles, store.AllocationCandle{
				Symbol:     store.TotalAssetSymbol,
				Ts:         ts,
				ValueOpen:  totalOpen,
				ValueHigh:  totalHigh,
				ValueLow:   totalLow,
				ValueClose: totalClose,
			})
		}
	}
	return candles
}
