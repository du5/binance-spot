package spot

import (
	"context"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"

	"binance-spot/tools"

	"github.com/adshao/go-binance/v2"
)

const quoteAsset = "USDT"

// RebalanceOptions 控制下单前的风控参数。
type RebalanceOptions struct {
	// MaxSlippage 是允许的最大滑点比例, 0.005 表示 0.5%。
	MaxSlippage float64
	// DepthLimit 是下单前查询订单薄的档位数量。
	DepthLimit int
}

type assetPosition struct {
	asset  string
	symbol string
	ratio  float64

	free   float64
	locked float64
	bid    float64
	ask    float64

	stepSize     float64
	minQty       float64
	maxQty       float64
	minNotional  float64
	qtyPrecision int

	quotePrecision             int
	quoteOrderQtyMarketAllowed bool
}

func (p *assetPosition) midPrice() float64 {
	return (p.bid + p.ask) / 2
}

type tradePlan struct {
	position    *assetPosition
	quoteAmount float64
}

// Rebalance 按给定比例调整组合: 先卖出超配资产, 再用卖出所得买入低配资产。
// ratios 是基础资产到目标权重的映射, 权重按总和归一化处理。
func (s *Spot) Rebalance(ctx context.Context, ratios map[string]float64, opts RebalanceOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if opts.MaxSlippage <= 0 || opts.MaxSlippage >= 1 {
		return fmt.Errorf("max_slippage 必须在 (0, 1) 之间, 当前为 %v", opts.MaxSlippage)
	}
	if opts.DepthLimit <= 0 {
		opts.DepthLimit = 500
	}

	positions, usdtBefore, err := s.loadPositions(ctx, ratios)
	if err != nil {
		return err
	}

	sells, buys, totalValue := buildPlans(positions)
	if totalValue <= 0 {
		log.Printf("跳过再平衡: 配置的资产当前没有价值")
		return nil
	}

	weightTotal := totalRatio(positions)
	log.Printf("开始再平衡: 配置资产总价值 %.2f %s (USDT 除外)", totalValue, quoteAsset)
	for _, position := range positions {
		currentValue := (position.free + position.locked) * position.midPrice()
		log.Printf("持仓 %s: 价值 %.2f %s, 当前占比 %.2f%%, 目标占比 %.2f%%",
			position.asset, currentValue, quoteAsset,
			currentValue/totalValue*100, position.ratio/weightTotal*100)
	}

	// 必须先完成全部卖出, 确保买入资金来自卖出所得。
	for _, plan := range sells {
		s.executeSell(ctx, plan, opts)
	}

	usdtAfter, err := s.getFreeBalance(ctx, quoteAsset)
	if err != nil {
		return fmt.Errorf("卖出后查询 %s 余额失败: %w", quoteAsset, err)
	}
	buyBudget := math.Max(0, usdtAfter-usdtBefore)
	totalBuyNeed := totalQuote(buys)
	if buyBudget > totalBuyNeed {
		buyBudget = totalBuyNeed
	}
	if buyBudget <= 0 || totalBuyNeed <= 0 {
		log.Printf("卖出阶段结束: 没有可用于买入的新增 %s", quoteAsset)
		return nil
	}

	log.Printf("卖出阶段结束: 可用于买入的 %s 预算 %.2f", quoteAsset, buyBudget)
	for _, plan := range buys {
		allocated := buyBudget * plan.quoteAmount / totalBuyNeed
		s.executeBuy(ctx, plan.position, allocated, opts)
	}
	log.Printf("再平衡完成: 买入预算 %.2f %s", buyBudget, quoteAsset)
	return nil
}

// loadPositions 拉取交易规则、行情、余额, 只加载配置中声明的资产。
func (s *Spot) loadPositions(ctx context.Context, ratios map[string]float64) ([]*assetPosition, float64, error) {
	if len(ratios) == 0 {
		return nil, 0, fmt.Errorf("没有配置任何资产比例")
	}

	assets := make([]string, 0, len(ratios))
	for asset, ratio := range ratios {
		if ratio <= 0 {
			return nil, 0, fmt.Errorf("%s 的目标比例必须大于 0", asset)
		}
		assets = append(assets, asset)
	}
	sort.Strings(assets)

	symbols := make([]string, len(assets))
	symbolToAsset := make(map[string]string, len(assets))
	for i, asset := range assets {
		symbol := asset + quoteAsset
		symbols[i] = symbol
		symbolToAsset[symbol] = asset
	}

	exchangeInfo, err := s.NewExchangeInfoService().Symbols(symbols...).Do(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("获取交易对信息失败: %w", err)
	}

	positions := make(map[string]*assetPosition, len(assets))
	for _, symbol := range exchangeInfo.Symbols {
		asset, ok := symbolToAsset[symbol.Symbol]
		if !ok {
			continue
		}
		if symbol.QuoteAsset != quoteAsset {
			return nil, 0, fmt.Errorf("%s 的计价资产为 %s, 需要 %s", symbol.Symbol, symbol.QuoteAsset, quoteAsset)
		}
		if !strings.EqualFold(symbol.BaseAsset, asset) {
			return nil, 0, fmt.Errorf("%s 的基础资产为 %s, 与配置的 %s 不一致", symbol.Symbol, symbol.BaseAsset, asset)
		}

		position := &assetPosition{
			asset:                      asset,
			symbol:                     symbol.Symbol,
			ratio:                      ratios[asset],
			quotePrecision:             symbol.QuoteAssetPrecision,
			quoteOrderQtyMarketAllowed: symbol.QuoteOrderQtyMarketAllowed,
		}
		applyFilters(position, symbol.Filters)
		if position.stepSize <= 0 {
			return nil, 0, fmt.Errorf("%s 缺少可用的数量步进 stepSize", symbol.Symbol)
		}
		positions[asset] = position
	}
	for _, asset := range assets {
		if positions[asset] == nil {
			return nil, 0, fmt.Errorf("交易所未返回交易对 %s%s", asset, quoteAsset)
		}
	}

	tickers, err := s.NewListBookTickersService().Symbols(symbols...).Do(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("获取买一卖一价失败: %w", err)
	}
	for _, ticker := range tickers {
		position, ok := positions[symbolToAsset[ticker.Symbol]]
		if !ok {
			continue
		}
		position.bid, err = parsePositiveFloat(ticker.BidPrice)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 买一价失败: %w", ticker.Symbol, err)
		}
		position.ask, err = parsePositiveFloat(ticker.AskPrice)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 卖一价失败: %w", ticker.Symbol, err)
		}
	}

	balances, err := s.getBalances(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, position := range positions {
		balance := balances[position.asset]
		position.free, err = parseNonNegativeFloat(balance.Free)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 可用余额失败: %w", position.asset, err)
		}
		position.locked, err = parseNonNegativeFloat(balance.Locked)
		if err != nil {
			return nil, 0, fmt.Errorf("解析 %s 冻结余额失败: %w", position.asset, err)
		}
	}

	usdtFree, err := parseNonNegativeFloat(balances[quoteAsset].Free)
	if err != nil {
		return nil, 0, fmt.Errorf("解析 %s 可用余额失败: %w", quoteAsset, err)
	}

	ordered := make([]*assetPosition, len(assets))
	for i, asset := range assets {
		ordered[i] = positions[asset]
	}
	return ordered, usdtFree, nil
}

// applyFilters 从交易所过滤器中提取数量步进、最小下单量和最小名义价值。
func applyFilters(position *assetPosition, filters []map[string]any) {
	var marketStep, marketMinQty, marketMaxQty float64
	for _, filter := range filters {
		filterType, _ := filter["filterType"].(string)
		switch filterType {
		case string(binance.SymbolFilterTypeLotSize):
			position.stepSize = filterFloat(filter, "stepSize")
			position.minQty = filterFloat(filter, "minQty")
			position.maxQty = filterFloat(filter, "maxQty")
		case string(binance.SymbolFilterTypeMarketLotSize):
			marketStep = filterFloat(filter, "stepSize")
			marketMinQty = filterFloat(filter, "minQty")
			marketMaxQty = filterFloat(filter, "maxQty")
		case string(binance.SymbolFilterTypeNotional), string(binance.SymbolFilterTypeMinNotional):
			if minNotional := filterFloat(filter, "minNotional"); minNotional > position.minNotional {
				position.minNotional = minNotional
			}
		}
	}
	// 市价单优先使用 MARKET_LOT_SIZE 的约束。
	if marketStep > 0 {
		position.stepSize = marketStep
		position.minQty = marketMinQty
		position.maxQty = marketMaxQty
	}
	position.qtyPrecision = tools.IncrementPrecision(position.stepSize)
}

func (s *Spot) getBalances(ctx context.Context) (map[string]binance.Balance, error) {
	account, err := s.NewGetAccountService().Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取账户余额失败: %w", err)
	}
	balances := make(map[string]binance.Balance, len(account.Balances))
	for _, balance := range account.Balances {
		balances[balance.Asset] = balance
	}
	return balances, nil
}

func (s *Spot) getFreeBalance(ctx context.Context, asset string) (float64, error) {
	balances, err := s.getBalances(ctx)
	if err != nil {
		return 0, err
	}
	return parseNonNegativeFloat(balances[asset].Free)
}

// buildPlans 计算每个资产相对目标权重的偏离: 超配卖出, 低配买入。
func buildPlans(positions []*assetPosition) (sells, buys []tradePlan, totalValue float64) {
	weightTotal := totalRatio(positions)
	for _, position := range positions {
		totalValue += (position.free + position.locked) * position.midPrice()
	}
	if totalValue <= 0 || weightTotal <= 0 {
		return nil, nil, totalValue
	}

	for _, position := range positions {
		currentValue := (position.free + position.locked) * position.midPrice()
		targetValue := totalValue * position.ratio / weightTotal
		difference := currentValue - targetValue
		switch {
		case difference > 0:
			sells = append(sells, tradePlan{position: position, quoteAmount: difference})
		case difference < 0:
			buys = append(buys, tradePlan{position: position, quoteAmount: -difference})
		}
	}
	return sells, buys, totalValue
}

// executeSell 在允许滑点内尽量卖出计划金额对应的数量。
func (s *Spot) executeSell(ctx context.Context, plan tradePlan, opts RebalanceOptions) {
	position := plan.position
	desiredQty := plan.quoteAmount / position.bid
	if desiredQty > position.free {
		desiredQty = position.free // 冻结中的资产无法卖出
	}
	if position.maxQty > 0 && desiredQty > position.maxQty {
		desiredQty = position.maxQty
	}
	if desiredQty <= 0 {
		log.Printf("跳过卖出 %s: 可用余额不足", position.symbol)
		return
	}

	depth, err := s.NewDepthService().Symbol(position.symbol).Limit(opts.DepthLimit).Do(ctx)
	if err != nil {
		log.Printf("跳过卖出 %s: 获取订单薄失败: %v", position.symbol, err)
		return
	}
	depthQuantity, estimatedQuote, bestBid, err := sellableWithinSlippage(depth.Bids, opts.MaxSlippage, desiredQty)
	if err != nil {
		log.Printf("跳过卖出 %s: %v", position.symbol, err)
		return
	}
	avgPrice := estimatedQuote / depthQuantity
	quantity := tools.FloorToIncrement(depthQuantity, position.stepSize)
	if quantity > position.free {
		quantity = tools.FloorToIncrement(position.free, position.stepSize)
	}
	notional := quantity * avgPrice
	if quantity <= 0 || quantity < position.minQty || notional < position.minNotional {
		log.Printf("跳过卖出 %s: 数量 %.12f / 名义价值 %.8f %s 低于交易所最小值", position.symbol, quantity, notional, quoteAsset)
		return
	}
	if quantity < desiredQty {
		log.Printf("卖出 %s 受订单薄滑点限制: 期望 %.12f, 可执行 %.12f, 最佳买价 %.8f, 预估均价 %.8f",
			position.symbol, desiredQty, quantity, bestBid, avgPrice)
	}

	response, err := s.NewCreateOrderService().
		Symbol(position.symbol).
		Side(binance.SideTypeSell).
		Type(binance.OrderTypeMarket).
		Quantity(tools.FormatFloat(quantity, position.qtyPrecision)).
		NewOrderRespType(binance.NewOrderRespTypeFULL).
		Do(ctx)
	if err != nil {
		log.Printf("卖出 %s 失败, 数量 %.12f: %v", position.symbol, quantity, err)
		return
	}
	log.Printf("卖出 %s 成功: 数量 %s, 获得 %s %s, 订单号 %d",
		position.symbol, response.ExecutedQuantity, response.CummulativeQuoteQuantity, quoteAsset, response.OrderID)
}

// executeBuy 在允许滑点内尽量花掉分配到的预算。
func (s *Spot) executeBuy(ctx context.Context, position *assetPosition, quoteAmount float64, opts RebalanceOptions) {
	if quoteAmount <= 0 {
		return
	}

	depth, err := s.NewDepthService().Symbol(position.symbol).Limit(opts.DepthLimit).Do(ctx)
	if err != nil {
		log.Printf("跳过买入 %s: 获取订单薄失败: %v", position.symbol, err)
		return
	}
	quantity, estimatedQuote, bestAsk, err := buyableWithinSlippage(depth.Asks, opts.MaxSlippage, quoteAmount)
	if err != nil {
		log.Printf("跳过买入 %s: %v", position.symbol, err)
		return
	}
	spend := tools.FloorToPrecision(estimatedQuote, position.quotePrecision)
	if spend < position.minNotional {
		log.Printf("跳过买入 %s: 金额 %.8f %s 低于交易所最小值 %.8f", position.symbol, spend, quoteAsset, position.minNotional)
		return
	}
	if spend < quoteAmount {
		log.Printf("买入 %s 受订单薄滑点限制: 期望 %s %.8f, 可执行 %.8f, 最佳卖价 %.8f, 预估均价 %.8f",
			position.symbol, quoteAsset, quoteAmount, spend, bestAsk, estimatedQuote/quantity)
	}

	service := s.NewCreateOrderService().
		Symbol(position.symbol).
		Side(binance.SideTypeBuy).
		Type(binance.OrderTypeMarket).
		NewOrderRespType(binance.NewOrderRespTypeFULL)

	if position.quoteOrderQtyMarketAllowed {
		service = service.QuoteOrderQty(tools.FormatFloat(spend, position.quotePrecision))
	} else {
		qty := tools.FloorToIncrement(quantity, position.stepSize)
		if position.maxQty > 0 && qty > position.maxQty {
			qty = tools.FloorToIncrement(position.maxQty, position.stepSize)
		}
		if qty <= 0 || qty < position.minQty || qty*bestAsk < position.minNotional {
			log.Printf("跳过买入 %s: 按数量下单的数量 %.12f 低于交易所最小值", position.symbol, qty)
			return
		}
		service = service.Quantity(tools.FormatFloat(qty, position.qtyPrecision))
	}

	response, err := service.Do(ctx)
	if err != nil {
		log.Printf("买入 %s 失败, 金额 %.8f %s: %v", position.symbol, spend, quoteAsset, err)
		return
	}
	log.Printf("买入 %s 成功: 数量 %s, 花费 %s %s, 订单号 %d",
		position.symbol, response.ExecutedQuantity, response.CummulativeQuoteQuantity, quoteAsset, response.OrderID)
}

// sellableWithinSlippage 返回买盘在允许滑点内可承接的数量与预估成交额。
func sellableWithinSlippage(bids []binance.Bid, maxSlippage, desiredQty float64) (quantity, quote, bestPrice float64, err error) {
	if len(bids) == 0 {
		return 0, 0, 0, fmt.Errorf("订单薄没有可用买盘")
	}
	bestPrice, _, err = parseLevel(bids[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("订单薄没有可用买盘: %w", err)
	}
	minPrice := bestPrice * (1 - maxSlippage)
	remaining := desiredQty
	for _, level := range bids {
		price, amount, levelErr := parseLevel(level)
		if levelErr != nil {
			return 0, 0, bestPrice, fmt.Errorf("解析买盘档位失败: %w", levelErr)
		}
		if price < minPrice {
			break
		}
		take := math.Min(amount, remaining)
		quantity += take
		quote += take * price
		remaining -= take
		if remaining <= 0 {
			break
		}
	}
	if quantity <= 0 {
		return 0, 0, bestPrice, fmt.Errorf("买盘在 %.4f%% 滑点内没有可成交深度", maxSlippage*100)
	}
	return quantity, quote, bestPrice, nil
}

// buyableWithinSlippage 返回卖盘在允许滑点内可承接的金额与预估数量。
func buyableWithinSlippage(asks []binance.Ask, maxSlippage, desiredQuote float64) (quantity, quote, bestPrice float64, err error) {
	if len(asks) == 0 {
		return 0, 0, 0, fmt.Errorf("订单薄没有可用卖盘")
	}
	bestPrice, _, err = parseLevel(asks[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("订单薄没有可用卖盘: %w", err)
	}
	maxPrice := bestPrice * (1 + maxSlippage)
	remaining := desiredQuote
	for _, level := range asks {
		price, amount, levelErr := parseLevel(level)
		if levelErr != nil {
			return 0, 0, bestPrice, fmt.Errorf("解析卖盘档位失败: %w", levelErr)
		}
		if price > maxPrice {
			break
		}
		levelQuote := price * amount
		takeQuote := math.Min(levelQuote, remaining)
		quantity += takeQuote / price
		quote += takeQuote
		remaining -= takeQuote
		if remaining <= 0 {
			break
		}
	}
	if quote <= 0 {
		return 0, 0, bestPrice, fmt.Errorf("卖盘在 %.4f%% 滑点内没有可成交深度", maxSlippage*100)
	}
	return quantity, quote, bestPrice, nil
}

func parseLevel(level binance.Bid) (price, quantity float64, err error) {
	price, quantity, err = level.Parse()
	if err != nil {
		return 0, 0, fmt.Errorf("解析档位价格/数量失败: %w", err)
	}
	if price <= 0 || quantity <= 0 {
		return 0, 0, fmt.Errorf("档位价格或数量非正")
	}
	return price, quantity, nil
}

func totalRatio(positions []*assetPosition) float64 {
	var total float64
	for _, position := range positions {
		total += position.ratio
	}
	return total
}

func totalQuote(plans []tradePlan) float64 {
	var total float64
	for _, plan := range plans {
		total += plan.quoteAmount
	}
	return total
}

func filterFloat(filter map[string]any, key string) float64 {
	value, _ := filter[key].(string)
	parsed, _ := strconv.ParseFloat(value, 64)
	return parsed
}

func parsePositiveFloat(value string) (float64, error) {
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("不是有效的正数 %q", value)
	}
	return parsed, nil
}

func parseNonNegativeFloat(value string) (float64, error) {
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("不是有效的非负数 %q", value)
	}
	return parsed, nil
}
