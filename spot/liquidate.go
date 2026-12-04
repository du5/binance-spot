package spot

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/adshao/go-binance/v2"
)

// LiquidateAll 把所有有 USDT 交易对的可用资产市价(限价 IOC)卖出为 USDT。
// dryRun 为 true 时只打印计划, 不提交订单。
func (s *Spot) LiquidateAll(ctx context.Context, opts RebalanceOptions, dryRun bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if opts.MaxSlippage <= 0 || opts.MaxSlippage >= 1 {
		return fmt.Errorf("max_slippage 必须在 (0, 1) 之间, 当前为 %v", opts.MaxSlippage)
	}
	if opts.DepthLimit <= 0 {
		opts.DepthLimit = 500
	}

	positions, usdtBefore, err := s.loadLiquidationPositions(ctx)
	if err != nil {
		return err
	}
	if len(positions) == 0 {
		log.Printf("没有需要清仓的资产, 当前 %s 余额 %.2f", quoteAsset, usdtBefore)
		return nil
	}

	symbols := make([]string, len(positions))
	positionsByAsset := make(map[string]*assetPosition, len(positions))
	symbolToAsset := make(map[string]string, len(positions))
	for index, position := range positions {
		symbols[index] = position.symbol
		positionsByAsset[position.asset] = position
		symbolToAsset[position.symbol] = position.asset
	}

	var market *marketStream
	if !opts.disableMarketStream {
		stream, err := startMarketStream(symbols)
		if err != nil {
			log.Printf("行情 WebSocket 启动失败, 回退 REST: %v", err)
		} else if err := stream.waitReady(symbols, marketStreamReadyTimeout); err != nil {
			log.Printf("行情 WebSocket 就绪失败, 回退 REST: %v", err)
			stream.close()
		} else {
			market = stream
			defer stream.close()
			log.Printf("行情 WebSocket 已就绪: %d 个交易对, %s 档深度", len(symbols), marketStreamLevels)
		}
	}

	if market != nil {
		missing := make([]string, 0)
		for _, position := range positions {
			bid, ask, ok := market.bestBidAsk(position.symbol)
			if !ok {
				missing = append(missing, position.symbol)
				continue
			}
			position.bid, position.ask = bid, ask
		}
		if len(missing) > 0 {
			if err := s.loadTickers(ctx, missing, positionsByAsset, symbolToAsset); err != nil {
				return err
			}
		}
	} else if err := s.loadTickers(ctx, symbols, positionsByAsset, symbolToAsset); err != nil {
		return err
	}

	var estimatedTotal float64
	for _, position := range positions {
		if position.bid <= 0 || position.ask <= 0 {
			return fmt.Errorf("%s 没有可用的买一/卖一价", position.symbol)
		}
		value := position.free * position.midPrice()
		estimatedTotal += value
		log.Printf("待清仓 %s: 可用 %.12f, 买一价 %.8f, 估值 %.2f %s", position.asset, position.free, position.bid, value, quoteAsset)
		if position.locked > 0 {
			log.Printf("%s 有冻结余额 %.12f, 本轮无法卖出", position.asset, position.locked)
		}
	}
	log.Printf("清仓计划: %d 个资产, 可用资产估值 %.2f %s, 当前 %s 余额 %.2f",
		len(positions), estimatedTotal, quoteAsset, quoteAsset, usdtBefore)

	if dryRun {
		log.Printf("dry-run 模式: 未提交任何订单")
		return nil
	}

	for _, position := range positions {
		plan := tradePlan{position: position, quoteAmount: position.free * position.bid}
		s.executeSell(ctx, plan, opts, market, nil)
	}

	usdtAfter, err := s.getFreeBalance(ctx, quoteAsset)
	if err != nil {
		return fmt.Errorf("清仓后查询 %s 余额失败: %w", quoteAsset, err)
	}
	log.Printf("清仓结束: %s 余额 %.2f (清仓前 %.2f)", quoteAsset, usdtAfter, usdtBefore)
	return nil
}

// loadLiquidationPositions 返回所有可用余额大于 0 且有 USDT 现货交易对的资产。
func (s *Spot) loadLiquidationPositions(ctx context.Context) ([]*assetPosition, float64, error) {
	balances, err := s.getBalances(ctx)
	if err != nil {
		return nil, 0, err
	}

	usdtFree, err := parseNonNegativeFloat(balances[quoteAsset].Free)
	if err != nil {
		return nil, 0, fmt.Errorf("解析 %s 可用余额失败: %w", quoteAsset, err)
	}

	exchangeInfo, err := s.NewExchangeInfoService().Do(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("获取交易对信息失败: %w", err)
	}

	usdtSymbols := make(map[string]*binance.Symbol)
	for index := range exchangeInfo.Symbols {
		symbol := &exchangeInfo.Symbols[index]
		if symbol.QuoteAsset == quoteAsset && symbol.Status == "TRADING" {
			usdtSymbols[symbol.BaseAsset] = symbol
		}
	}

	positions := make([]*assetPosition, 0)
	for asset, balance := range balances {
		if strings.EqualFold(asset, quoteAsset) {
			continue
		}
		free, err := parseNonNegativeFloat(balance.Free)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 可用余额失败: %w", asset, err)
		}
		locked, err := parseNonNegativeFloat(balance.Locked)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 冻结余额失败: %w", asset, err)
		}
		if free <= 0 {
			if locked > 0 {
				log.Printf("跳过 %s: 只有冻结余额 %.12f, 无法卖出", asset, locked)
			}
			continue
		}

		symbol, ok := usdtSymbols[asset]
		if !ok {
			log.Printf("跳过 %s: 没有可交易的 %s%s 交易对", asset, asset, quoteAsset)
			continue
		}

		position := &assetPosition{
			asset:  asset,
			symbol: symbol.Symbol,
			free:   free,
			locked: locked,
		}
		applyFilters(position, symbol.Filters)
		if position.stepSize <= 0 || position.tickSize <= 0 {
			log.Printf("跳过 %s: 交易规则缺少 stepSize/tickSize", symbol.Symbol)
			continue
		}
		positions = append(positions, position)
	}

	sort.Slice(positions, func(i, j int) bool { return positions[i].asset < positions[j].asset })
	return positions, usdtFree, nil
}
