package live

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"binance-spot/spot"
	"binance-spot/store"
)

const (
	// backfillChunkSeconds 是单次 REST K 线请求覆盖的最大秒数 (币安 limit 上限 1000)。
	backfillChunkSeconds   = 1000
	backfillRequestTimeout = 15 * time.Second
	backfillWriteBatch     = 1000
)

// KlineReader 是可选只读接口; 程序重启后用 REST 1 秒价格 K 线补齐停机空档。
type KlineReader interface {
	Klines(ctx context.Context, symbol, interval string, startTime, endTime int64, limit int) ([]spot.PriceKline, error)
}

type backfillAsset struct {
	asset        string
	symbol       string
	quantity     float64
	targetWeight float64
	quote        bool
}

func (s *Service) latestCandleTs() int64 {
	s.candleMu.Lock()
	writer := s.candleWriter
	s.candleMu.Unlock()
	if writer == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ts, err := writer.LatestAllocationCandleTs(ctx)
	if err != nil {
		log.Printf("读取最新 K 线时间失败: %v", err)
		return 0
	}
	return ts
}

// backfillGap 在行情订阅启动后通过 REST 1 秒 K 线补齐上次落库到本次启动之间的空档。
// 空档内使用当前账户余额估算持仓价值与占比 (停机期间未执行再平衡)。
func (s *Service) backfillGap(ctx context.Context, lastTs int64) {
	if lastTs <= 0 || ctx.Err() != nil || s.client == nil {
		return
	}
	if _, ok := s.client.(KlineReader); !ok {
		return
	}

	now := time.Now().Unix()
	endTs := now - 1
	startTs := lastTs + 1
	if startTs > endTs {
		return
	}

	log.Printf("开始通过 REST 1 秒 K 线补齐停机空档: %d 秒 (%d - %d)", endTs-startTs+1, startTs, endTs)
	written, err := s.fillGap(ctx, startTs, endTs)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("补齐 K 线空档失败: %v", err)
		}
		return
	}
	log.Printf("补齐 K 线空档完成: 写入 %d 根 1 秒 K 线 (%d - %d)", written, startTs, endTs)
}

func (s *Service) fillGap(ctx context.Context, startTs, endTs int64) (int, error) {
	reader, ok := s.client.(KlineReader)
	if !ok {
		return 0, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	balances, err := s.client.Balances(reqCtx)
	cancel()
	if err != nil {
		return 0, fmt.Errorf("获取账户余额失败: %w", err)
	}
	assets := s.buildBackfillAssets(balances)
	if len(assets) == 0 {
		return 0, nil
	}

	written := 0
	for chunkStart := startTs; chunkStart <= endTs; chunkStart += backfillChunkSeconds {
		if ctx.Err() != nil {
			return written, ctx.Err()
		}
		chunkEnd := min(chunkStart+backfillChunkSeconds-1, endTs)
		klinesBySymbol, err := s.fetchKlineChunk(ctx, reader, assets, chunkStart, chunkEnd)
		if err != nil {
			if ctx.Err() != nil {
				return written, ctx.Err()
			}
			log.Printf("补齐 K 线空档 [%d, %d] 获取行情失败, 跳过该段: %v", chunkStart, chunkEnd, err)
			continue
		}
		candles := buildGapCandles(assets, klinesBySymbol, chunkStart, chunkEnd)
		if err := s.writeBackfillCandles(ctx, candles); err != nil {
			if ctx.Err() != nil {
				return written, ctx.Err()
			}
			return written, err
		}
		written += len(candles)
	}
	return written, nil
}

func (s *Service) buildBackfillAssets(balances map[string]spot.AssetBalance) []backfillAsset {
	weightTotal := 0.0
	for _, ratio := range s.ratios {
		weightTotal += ratio
	}
	if weightTotal <= 0 {
		return nil
	}

	names := make([]string, 0, len(s.ratios))
	for asset := range s.ratios {
		names = append(names, asset)
	}
	sort.Strings(names)

	assets := make([]backfillAsset, 0, len(names))
	for _, asset := range names {
		balance := balances[asset]
		quote := asset == quoteAsset
		symbol := asset
		if !quote {
			symbol = asset + quoteAsset
		}
		assets = append(assets, backfillAsset{
			asset:        asset,
			symbol:       symbol,
			quantity:     balance.Free + balance.Locked,
			targetWeight: s.ratios[asset] / weightTotal * 100,
			quote:        quote,
		})
	}
	return assets
}

func (s *Service) fetchKlineChunk(ctx context.Context, reader KlineReader, assets []backfillAsset, startTs, endTs int64) (map[string]map[int64]spot.PriceKline, error) {
	result := make(map[string]map[int64]spot.PriceKline, len(assets))
	limit := int(endTs - startTs + 1)
	for _, asset := range assets {
		if asset.quote || asset.quantity <= 0 {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, backfillRequestTimeout)
		klines, err := reader.Klines(reqCtx, asset.symbol, "1s", startTs*1000, endTs*1000, limit)
		cancel()
		if err != nil {
			return nil, err
		}
		byTs := make(map[int64]spot.PriceKline, len(klines))
		for _, kline := range klines {
			ts := kline.OpenTime / 1000
			if ts < startTs || ts > endTs {
				continue
			}
			if kline.Open <= 0 || kline.High <= 0 || kline.Low <= 0 || kline.Close <= 0 {
				continue
			}
			byTs[ts] = kline
		}
		result[asset.symbol] = byTs
	}
	return result, nil
}

// buildGapCandles 用各资产 1 秒价格 OHLC 和当前持仓数量还原组合价值/占比 K 线。
// 总资产 high/low 为各资产 high/low 之和 (上/下界近似), 占比 high/low 由对应价值与总资产推导。
func buildGapCandles(assets []backfillAsset, klinesBySymbol map[string]map[int64]spot.PriceKline, startTs, endTs int64) []store.AllocationCandle {
	count := int(endTs - startTs + 1)
	if count <= 0 || len(assets) == 0 {
		return nil
	}
	candles := make([]store.AllocationCandle, 0, count*(len(assets)+1))
	open := make([]float64, len(assets))
	high := make([]float64, len(assets))
	low := make([]float64, len(assets))
	closePrice := make([]float64, len(assets))

	for ts := startTs; ts <= endTs; ts++ {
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

func (s *Service) writeBackfillCandles(ctx context.Context, candles []store.AllocationCandle) error {
	if len(candles) == 0 {
		return nil
	}
	s.candleMu.Lock()
	writer := s.candleWriter
	s.candleMu.Unlock()
	if writer == nil {
		return nil
	}
	for i := 0; i < len(candles); i += backfillWriteBatch {
		end := min(i+backfillWriteBatch, len(candles))
		writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := writer.UpsertAllocationCandles(writeCtx, candles[i:end])
		cancel()
		if err != nil {
			return fmt.Errorf("写入补齐 K 线失败: %w", err)
		}
	}
	return nil
}
