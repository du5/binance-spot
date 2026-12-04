package spot

import (
	"context"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"binance-spot/store"
	"binance-spot/tools"

	"github.com/adshao/go-binance/v2"
)

const quoteAsset = "USDT"

const (
	// truncationRetryInterval 是受滑点截断后继续吃深度的等待时间。
	truncationRetryInterval = time.Second
	// maxTruncationRounds 限制单个计划的追加轮数, 防止订单薄长期无法承接时无限循环。
	maxTruncationRounds = 60
)

// RebalanceOptions 控制下单前的风控参数。
type RebalanceOptions struct {
	// MaxSlippage 是允许的最大滑点比例, 0.005 表示 0.5%。
	MaxSlippage float64
	// DepthLimit 是 REST 回退时查询订单薄的档位数量。
	DepthLimit int

	// disableMarketStream 仅供测试使用, 禁止连接真实 WebSocket 行情。
	disableMarketStream bool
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

	tickSize       float64
	pricePrecision int
}

func (p *assetPosition) midPrice() float64 {
	return (p.bid + p.ask) / 2
}

type tradePlan struct {
	position    *assetPosition
	quoteAmount float64
}

type portfolioSnapshot struct {
	positions  []*assetPosition
	usdtFree   float64
	usdtLocked float64
	usdtRatio  float64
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

	run := s.startRun(ctx)

	// 再平衡期间订阅订单薄, 用 WSS 行情替代 bookTicker / depth 的 REST 轮询;
	// 订阅失败或超时则回退 REST, 不影响交易流程。
	symbols := cryptoSymbols(ratios)
	var market *marketStream
	if len(symbols) > 0 && !opts.disableMarketStream {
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

	snapshot, err := s.loadPortfolio(ctx, ratios, market)
	if err != nil {
		run.finish(0, 0, "failed", err.Error())
		return err
	}

	sells, buys, totalValue, targetUsdtValue, weightTotal := buildPlans(snapshot)
	run.recordSnapshot(totalValue, snapshot.usdtFree, snapshot, weightTotal)
	if totalValue <= 0 {
		log.Printf("跳过再平衡: 配置的资产当前没有价值")
		run.finish(snapshot.usdtFree, 0, "skipped", "配置的资产当前没有价值")
		return nil
	}
	if len(sells) == 0 && len(buys) == 0 {
		log.Printf("资产比例已达标, 无需交易")
		run.finish(snapshot.usdtFree, 0, "skipped", "资产比例已达标")
		return nil
	}

	log.Printf("开始再平衡: 组合总价值 %.2f %s", totalValue, quoteAsset)
	for _, position := range snapshot.positions {
		currentValue := (position.free + position.locked) * position.midPrice()
		log.Printf("持仓 %s: 价值 %.2f %s, 当前占比 %.2f%%, 目标占比 %.2f%%",
			position.asset, currentValue, quoteAsset,
			currentValue/totalValue*100, position.ratio/weightTotal*100)
	}
	if snapshot.usdtRatio > 0 {
		usdtValue := snapshot.usdtFree + snapshot.usdtLocked
		log.Printf("持仓 %s: 价值 %.2f %s, 当前占比 %.2f%%, 目标占比 %.2f%%",
			quoteAsset, usdtValue, quoteAsset,
			usdtValue/totalValue*100, snapshot.usdtRatio/weightTotal*100)
	}

	// 必须先完成全部卖出, 用卖出所得补足低配资产和 USDT 目标。
	for _, plan := range sells {
		s.executeSell(ctx, plan, opts, market, run)
	}

	usdtFreeAfter, err := s.getFreeBalance(ctx, quoteAsset)
	if err != nil {
		err = fmt.Errorf("卖出后查询 %s 余额失败: %w", quoteAsset, err)
		run.finish(0, 0, "failed", err.Error())
		return err
	}

	var buyBudget float64
	if snapshot.usdtRatio > 0 {
		// USDT 也参与比例: 只使用超出目标 USDT 价值的部分, 且不能动用冻结余额。
		usdtTotalAfter := usdtFreeAfter + snapshot.usdtLocked
		buyBudget = math.Max(0, usdtTotalAfter-targetUsdtValue)
		if buyBudget > usdtFreeAfter {
			buyBudget = usdtFreeAfter
		}
	} else {
		// 未配置 USDT 时保持旧语义: 只使用本轮卖出新增的 USDT。
		buyBudget = math.Max(0, usdtFreeAfter-snapshot.usdtFree)
	}
	totalBuyNeed := totalQuote(buys)
	if buyBudget > totalBuyNeed {
		buyBudget = totalBuyNeed
	}
	if buyBudget <= 0 || totalBuyNeed <= 0 {
		log.Printf("卖出阶段结束: 没有可用于买入的 %s 预算", quoteAsset)
		run.finish(usdtFreeAfter, 0, "completed", "")
		return nil
	}

	log.Printf("卖出阶段结束: 可用于买入的 %s 预算 %.2f", quoteAsset, buyBudget)
	for _, plan := range buys {
		allocated := buyBudget * plan.quoteAmount / totalBuyNeed
		s.executeBuy(ctx, plan.position, allocated, opts, market, run)
	}
	log.Printf("再平衡完成: 买入预算 %.2f %s", buyBudget, quoteAsset)
	run.finish(usdtFreeAfter, buyBudget, "completed", "")
	return nil
}

// rebalanceRun 负责把一次再平衡的进度写入记录器; 未配置记录器时所有方法为空操作。
type rebalanceRun struct {
	recorder store.Recorder
	id       int64
}

func (s *Spot) startRun(ctx context.Context) *rebalanceRun {
	if s.recorder == nil {
		return nil
	}
	id, err := s.recorder.StartRebalance(ctx, time.Now().UTC())
	if err != nil {
		log.Printf("记录再平衡开始失败: %v", err)
		return nil
	}
	return &rebalanceRun{recorder: s.recorder, id: id}
}

func (r *rebalanceRun) recordSnapshot(totalValue, usdtBefore float64, snapshot *portfolioSnapshot, weightTotal float64) {
	if r == nil || r.recorder == nil {
		return
	}
	positions := make([]store.PositionRecord, 0, len(snapshot.positions))
	for _, position := range snapshot.positions {
		currentValue := (position.free + position.locked) * position.midPrice()
		targetValue := 0.0
		if weightTotal > 0 {
			targetValue = totalValue * position.ratio / weightTotal
		}
		positions = append(positions, store.PositionRecord{
			Asset:        position.asset,
			Symbol:       position.symbol,
			Ratio:        position.ratio,
			Free:         position.free,
			Locked:       position.locked,
			Bid:          position.bid,
			Ask:          position.ask,
			CurrentValue: currentValue,
			TargetValue:  targetValue,
		})
	}
	// USDT 参与比例时也作为现金持仓记录, 便于看板完整展示目标仓位。
	if snapshot.usdtRatio > 0 {
		usdtValue := snapshot.usdtFree + snapshot.usdtLocked
		targetValue := 0.0
		if weightTotal > 0 {
			targetValue = totalValue * snapshot.usdtRatio / weightTotal
		}
		positions = append(positions, store.PositionRecord{
			Asset:        quoteAsset,
			Symbol:       quoteAsset,
			Ratio:        snapshot.usdtRatio,
			Free:         snapshot.usdtFree,
			Locked:       snapshot.usdtLocked,
			Bid:          1,
			Ask:          1,
			CurrentValue: usdtValue,
			TargetValue:  targetValue,
		})
	}

	recordCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.recorder.RecordSnapshot(recordCtx, r.id, totalValue, usdtBefore, positions); err != nil {
		log.Printf("记录持仓快照失败: %v", err)
	}
}

func (r *rebalanceRun) recordOrder(order store.OrderRecord) {
	if r == nil || r.recorder == nil {
		return
	}
	recordCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.recorder.RecordOrder(recordCtx, r.id, order); err != nil {
		log.Printf("记录订单失败: %v", err)
	}
}

func (r *rebalanceRun) finish(usdtAfter, buyBudget float64, status, errMsg string) {
	if r == nil || r.recorder == nil {
		return
	}
	recordCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.recorder.FinishRebalance(recordCtx, r.id, usdtAfter, buyBudget, status, errMsg); err != nil {
		log.Printf("记录再平衡结束失败: %v", err)
	}
}

// loadPortfolio 拉取交易规则、行情与余额。USDT 作为现金资产单独处理, 不计入 positions。
// market 非空时买一/卖一价优先取自 WebSocket 快照。
func (s *Spot) loadPortfolio(ctx context.Context, ratios map[string]float64, market *marketStream) (*portfolioSnapshot, error) {
	if len(ratios) == 0 {
		return nil, fmt.Errorf("没有配置任何资产比例")
	}

	snapshot := &portfolioSnapshot{}
	cryptoRatios := make(map[string]float64, len(ratios))
	for asset, ratio := range ratios {
		if ratio <= 0 {
			return nil, fmt.Errorf("%s 的目标比例必须大于 0", asset)
		}
		if strings.EqualFold(asset, quoteAsset) {
			snapshot.usdtRatio = ratio
			continue
		}
		cryptoRatios[asset] = ratio
	}

	balances, err := s.getBalances(ctx)
	if err != nil {
		return nil, err
	}
	snapshot.usdtFree, err = parseNonNegativeFloat(balances[quoteAsset].Free)
	if err != nil {
		return nil, fmt.Errorf("解析 %s 可用余额失败: %w", quoteAsset, err)
	}
	snapshot.usdtLocked, err = parseNonNegativeFloat(balances[quoteAsset].Locked)
	if err != nil {
		return nil, fmt.Errorf("解析 %s 冻结余额失败: %w", quoteAsset, err)
	}

	// 只配置了 USDT 时没有可交易资产。
	if len(cryptoRatios) == 0 {
		return snapshot, nil
	}

	assets := make([]string, 0, len(cryptoRatios))
	for asset := range cryptoRatios {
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
		return nil, fmt.Errorf("获取交易对信息失败: %w", err)
	}

	positions := make(map[string]*assetPosition, len(assets))
	for _, symbol := range exchangeInfo.Symbols {
		asset, ok := symbolToAsset[symbol.Symbol]
		if !ok {
			continue
		}
		if symbol.QuoteAsset != quoteAsset {
			return nil, fmt.Errorf("%s 的计价资产为 %s, 需要 %s", symbol.Symbol, symbol.QuoteAsset, quoteAsset)
		}
		if !strings.EqualFold(symbol.BaseAsset, asset) {
			return nil, fmt.Errorf("%s 的基础资产为 %s, 与配置的 %s 不一致", symbol.Symbol, symbol.BaseAsset, asset)
		}

		position := &assetPosition{
			asset:  asset,
			symbol: symbol.Symbol,
			ratio:  cryptoRatios[asset],
		}
		applyFilters(position, symbol.Filters)
		if position.stepSize <= 0 {
			return nil, fmt.Errorf("%s 缺少可用的数量步进 stepSize", symbol.Symbol)
		}
		if position.tickSize <= 0 {
			return nil, fmt.Errorf("%s 缺少可用的价格步进 tickSize", symbol.Symbol)
		}
		positions[asset] = position
	}
	for _, asset := range assets {
		if positions[asset] == nil {
			return nil, fmt.Errorf("交易所未返回交易对 %s%s", asset, quoteAsset)
		}
	}

	for _, position := range positions {
		balance := balances[position.asset]
		position.free, err = parseNonNegativeFloat(balance.Free)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 可用余额失败: %w", position.asset, err)
		}
		position.locked, err = parseNonNegativeFloat(balance.Locked)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 冻结余额失败: %w", position.asset, err)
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
			if err := s.loadTickers(ctx, missing, positions, symbolToAsset); err != nil {
				return nil, err
			}
		}
	} else if err := s.loadTickers(ctx, symbols, positions, symbolToAsset); err != nil {
		return nil, err
	}

	for _, position := range positions {
		if position.bid <= 0 || position.ask <= 0 {
			return nil, fmt.Errorf("%s 没有可用的买一/卖一价", position.symbol)
		}
	}

	ordered := make([]*assetPosition, len(assets))
	for i, asset := range assets {
		ordered[i] = positions[asset]
	}
	snapshot.positions = ordered
	return snapshot, nil
}

// loadTickers 通过 REST 补全买一/卖一价, 用于 WebSocket 未覆盖或数据过期的交易对。
func (s *Spot) loadTickers(ctx context.Context, symbols []string, positions map[string]*assetPosition, symbolToAsset map[string]string) error {
	tickers, err := s.NewListBookTickersService().Symbols(symbols...).Do(ctx)
	if err != nil {
		return fmt.Errorf("获取买一卖一价失败: %w", err)
	}
	for _, ticker := range tickers {
		position, ok := positions[symbolToAsset[ticker.Symbol]]
		if !ok {
			continue
		}
		position.bid, err = parsePositiveFloat(ticker.BidPrice)
		if err != nil {
			return fmt.Errorf("解析 %s 买一价失败: %w", ticker.Symbol, err)
		}
		position.ask, err = parsePositiveFloat(ticker.AskPrice)
		if err != nil {
			return fmt.Errorf("解析 %s 卖一价失败: %w", ticker.Symbol, err)
		}
	}
	return nil
}

// applyFilters 从交易所过滤器中提取价格步进、数量步进、最小下单量和最小名义价值。
// 统一使用限价单, 因此数量约束取 LOT_SIZE, 不使用 MARKET_LOT_SIZE。
func applyFilters(position *assetPosition, filters []map[string]any) {
	for _, filter := range filters {
		filterType, _ := filter["filterType"].(string)
		switch filterType {
		case string(binance.SymbolFilterTypePriceFilter):
			position.tickSize = filterFloat(filter, "tickSize")
		case string(binance.SymbolFilterTypeLotSize):
			position.stepSize = filterFloat(filter, "stepSize")
			position.minQty = filterFloat(filter, "minQty")
			position.maxQty = filterFloat(filter, "maxQty")
		case string(binance.SymbolFilterTypeNotional), string(binance.SymbolFilterTypeMinNotional):
			if minNotional := filterFloat(filter, "minNotional"); minNotional > position.minNotional {
				position.minNotional = minNotional
			}
		}
	}
	position.qtyPrecision = tools.IncrementPrecision(position.stepSize)
	position.pricePrecision = tools.IncrementPrecision(position.tickSize)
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
// USDT 参与估值和目标占比, 但不产生交易计划, 只用于计算买入预算。
func buildPlans(snapshot *portfolioSnapshot) (sells, buys []tradePlan, totalValue, targetUsdtValue, weightTotal float64) {
	weightTotal = totalRatio(snapshot.positions) + snapshot.usdtRatio
	for _, position := range snapshot.positions {
		totalValue += (position.free + position.locked) * position.midPrice()
	}
	// 只有 USDT 参与比例时才计入组合总值; 未配置时保持旧语义。
	if snapshot.usdtRatio > 0 {
		totalValue += snapshot.usdtFree + snapshot.usdtLocked
	}
	if totalValue <= 0 || weightTotal <= 0 {
		return nil, nil, totalValue, 0, weightTotal
	}

	for _, position := range snapshot.positions {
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
	targetUsdtValue = totalValue * snapshot.usdtRatio / weightTotal
	return sells, buys, totalValue, targetUsdtValue, weightTotal
}

// executeSell 以滑点边界为限价 (IOC) 卖出计划数量; 被截断或部分成交时等待后重新查询深度继续。
func (s *Spot) executeSell(ctx context.Context, plan tradePlan, opts RebalanceOptions, market *marketStream, run *rebalanceRun) {
	position := plan.position
	remaining := plan.quoteAmount / position.bid
	if remaining > position.free {
		remaining = position.free // 冻结中的资产无法卖出
	}
	if position.maxQty > 0 && remaining > position.maxQty {
		remaining = position.maxQty
	}
	if remaining <= 0 {
		log.Printf("跳过卖出 %s: 可用余额不足", position.symbol)
		return
	}

	for round := 1; remaining > 0 && round <= maxTruncationRounds; round++ {
		bids, _, err := s.orderBook(ctx, position.symbol, opts, market)
		if err != nil {
			log.Printf("跳过卖出 %s: %v", position.symbol, err)
			return
		}
		bestBid, err := bestBidPrice(bids)
		if err != nil {
			log.Printf("跳过卖出 %s: %v", position.symbol, err)
			return
		}
		limitPrice := tools.CeilToIncrement(bestBid*(1-opts.MaxSlippage), position.tickSize)
		if limitPrice <= 0 {
			log.Printf("跳过卖出 %s: 计算出的限价无效", position.symbol)
			return
		}
		depthQuantity, _, err := sellableAtPrice(bids, limitPrice, remaining)
		if err != nil {
			log.Printf("跳过卖出 %s: %v", position.symbol, err)
			return
		}
		quantity := tools.FloorToIncrement(depthQuantity, position.stepSize)
		if quantity > position.free {
			quantity = tools.FloorToIncrement(position.free, position.stepSize)
		}
		notional := quantity * limitPrice
		if quantity <= 0 || quantity < position.minQty || notional < position.minNotional {
			log.Printf("跳过卖出 %s: 数量 %.12f / 名义价值 %.8f %s 低于交易所最小值", position.symbol, quantity, notional, quoteAsset)
			return
		}
		if quantity < remaining {
			log.Printf("卖出 %s 受订单薄滑点限制: 期望 %.12f, 本轮可执行 %.12f, 限价 %.8f, 最佳买价 %.8f",
				position.symbol, remaining, quantity, limitPrice, bestBid)
		}

		response, err := s.NewCreateOrderService().
			Symbol(position.symbol).
			Side(binance.SideTypeSell).
			Type(binance.OrderTypeLimit).
			TimeInForce(binance.TimeInForceTypeIOC).
			Price(tools.FormatFloat(limitPrice, position.pricePrecision)).
			Quantity(tools.FormatFloat(quantity, position.qtyPrecision)).
			NewOrderRespType(binance.NewOrderRespTypeFULL).
			Do(ctx)
		if err != nil {
			run.recordOrder(store.OrderRecord{
				CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "SELL",
				LimitPrice: limitPrice, Quantity: quantity, Status: "ERROR", Error: err.Error(),
			})
			log.Printf("卖出 %s 失败, 数量 %.12f, 限价 %.8f: %v", position.symbol, quantity, limitPrice, err)
			return
		}

		executed, err := parseNonNegativeFloat(response.ExecutedQuantity)
		if err != nil {
			run.recordOrder(store.OrderRecord{
				CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "SELL",
				OrderID: response.OrderID, LimitPrice: limitPrice, Quantity: quantity,
				Status: "ERROR", Error: fmt.Sprintf("异常成交数量 %q", response.ExecutedQuantity),
			})
			log.Printf("卖出 %s 返回异常成交数量 %q, 停止继续卖出", position.symbol, response.ExecutedQuantity)
			return
		}
		quoteAmount, _ := parseNonNegativeFloat(response.CummulativeQuoteQuantity)
		run.recordOrder(store.OrderRecord{
			CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "SELL",
			OrderID: response.OrderID, LimitPrice: limitPrice, Quantity: quantity,
			ExecutedQty: executed, QuoteAmount: quoteAmount, Status: string(response.Status),
		})
		remaining -= executed
		if executed > 0 {
			log.Printf("卖出 %s 成功: 数量 %s, 获得 %s %s, 订单号 %d",
				position.symbol, response.ExecutedQuantity, response.CummulativeQuoteQuantity, quoteAsset, response.OrderID)
		} else {
			log.Printf("卖出 %s 本轮未成交, 限价 %.8f", position.symbol, limitPrice)
		}

		if remaining <= 0 {
			break
		}
		if remaining < position.minQty || remaining*limitPrice < position.minNotional {
			log.Printf("卖出 %s 剩余 %.12f 低于交易所最小值, 结束本轮卖出", position.symbol, remaining)
			break
		}
		log.Printf("卖出 %s 等待 %s 后继续卖出剩余 %.12f", position.symbol, truncationRetryInterval, remaining)
		time.Sleep(truncationRetryInterval)
	}
	if remaining > 0 {
		log.Printf("卖出 %s 仍有 %.12f 未成交, 留待下次再平衡", position.symbol, remaining)
	}
}

// executeBuy 以滑点边界为限价 (IOC) 买入; 被截断或部分成交时等待后重新查询深度继续。
func (s *Spot) executeBuy(ctx context.Context, position *assetPosition, quoteAmount float64, opts RebalanceOptions, market *marketStream, run *rebalanceRun) {
	remaining := quoteAmount
	if remaining <= 0 {
		return
	}

	for round := 1; remaining > 0 && round <= maxTruncationRounds; round++ {
		_, asks, err := s.orderBook(ctx, position.symbol, opts, market)
		if err != nil {
			log.Printf("跳过买入 %s: %v", position.symbol, err)
			return
		}
		bestAsk, err := bestAskPrice(asks)
		if err != nil {
			log.Printf("跳过买入 %s: %v", position.symbol, err)
			return
		}
		limitPrice := tools.FloorToIncrement(bestAsk*(1+opts.MaxSlippage), position.tickSize)
		if limitPrice <= 0 {
			log.Printf("跳过买入 %s: 计算出的限价无效", position.symbol)
			return
		}
		depthQuantity, _, err := buyableAtPrice(asks, limitPrice, remaining)
		if err != nil {
			log.Printf("跳过买入 %s: %v", position.symbol, err)
			return
		}
		// 限价单按数量下单: 数量同时受预算与限价内深度约束, 保证花费不超过预算。
		quantity := math.Min(depthQuantity, remaining/limitPrice)
		quantity = tools.FloorToIncrement(quantity, position.stepSize)
		if position.maxQty > 0 && quantity > position.maxQty {
			quantity = tools.FloorToIncrement(position.maxQty, position.stepSize)
		}
		notional := quantity * limitPrice
		if quantity <= 0 || quantity < position.minQty || notional < position.minNotional {
			log.Printf("跳过买入 %s: 数量 %.12f / 名义价值 %.8f %s 低于交易所最小值", position.symbol, quantity, notional, quoteAsset)
			return
		}
		if notional < remaining {
			log.Printf("买入 %s 受订单薄滑点/预算限制: 期望 %s %.8f, 本轮可执行 %.8f, 限价 %.8f, 最佳卖价 %.8f",
				position.symbol, quoteAsset, remaining, notional, limitPrice, bestAsk)
		}

		response, err := s.NewCreateOrderService().
			Symbol(position.symbol).
			Side(binance.SideTypeBuy).
			Type(binance.OrderTypeLimit).
			TimeInForce(binance.TimeInForceTypeIOC).
			Price(tools.FormatFloat(limitPrice, position.pricePrecision)).
			Quantity(tools.FormatFloat(quantity, position.qtyPrecision)).
			NewOrderRespType(binance.NewOrderRespTypeFULL).
			Do(ctx)
		if err != nil {
			run.recordOrder(store.OrderRecord{
				CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "BUY",
				LimitPrice: limitPrice, Quantity: quantity, Status: "ERROR", Error: err.Error(),
			})
			log.Printf("买入 %s 失败, 数量 %.12f, 限价 %.8f: %v", position.symbol, quantity, limitPrice, err)
			return
		}

		spent, err := parseNonNegativeFloat(response.CummulativeQuoteQuantity)
		if err != nil {
			run.recordOrder(store.OrderRecord{
				CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "BUY",
				OrderID: response.OrderID, LimitPrice: limitPrice, Quantity: quantity,
				Status: "ERROR", Error: fmt.Sprintf("异常成交金额 %q", response.CummulativeQuoteQuantity),
			})
			log.Printf("买入 %s 返回异常成交金额 %q, 停止继续买入", position.symbol, response.CummulativeQuoteQuantity)
			return
		}
		executedQty, _ := parseNonNegativeFloat(response.ExecutedQuantity)
		run.recordOrder(store.OrderRecord{
			CreatedAt: time.Now().UTC(), Symbol: position.symbol, Side: "BUY",
			OrderID: response.OrderID, LimitPrice: limitPrice, Quantity: quantity,
			ExecutedQty: executedQty, QuoteAmount: spent, Status: string(response.Status),
		})
		remaining -= spent
		if spent > 0 {
			log.Printf("买入 %s 成功: 数量 %s, 花费 %s %s, 订单号 %d",
				position.symbol, response.ExecutedQuantity, response.CummulativeQuoteQuantity, quoteAsset, response.OrderID)
		} else {
			log.Printf("买入 %s 本轮未成交, 限价 %.8f", position.symbol, limitPrice)
		}

		if remaining <= 0 {
			break
		}
		if remaining < position.minNotional {
			log.Printf("买入 %s 剩余 %.8f %s 低于交易所最小值, 结束本轮买入", position.symbol, remaining, quoteAsset)
			break
		}
		log.Printf("买入 %s 等待 %s 后继续买入剩余 %.8f %s", position.symbol, truncationRetryInterval, remaining, quoteAsset)
		time.Sleep(truncationRetryInterval)
	}
	if remaining > 0 {
		log.Printf("买入 %s 仍有 %.8f %s 未成交, 留待下次再平衡", position.symbol, remaining, quoteAsset)
	}
}

// orderBook 返回最新订单薄: 优先使用 WebSocket 快照, 数据缺失或过期时回退 REST。
func (s *Spot) orderBook(ctx context.Context, symbol string, opts RebalanceOptions, market *marketStream) ([]binance.Bid, []binance.Ask, error) {
	if market != nil {
		if bids, asks, ok := market.snapshot(symbol, marketDataMaxAge); ok {
			return bids, asks, nil
		}
	}
	depth, err := s.NewDepthService().Symbol(symbol).Limit(opts.DepthLimit).Do(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("获取订单薄失败: %w", err)
	}
	return depth.Bids, depth.Asks, nil
}

// cryptoSymbols 返回配置中除 USDT 外的交易对列表。
func cryptoSymbols(ratios map[string]float64) []string {
	symbols := make([]string, 0, len(ratios))
	for asset := range ratios {
		if strings.EqualFold(asset, quoteAsset) {
			continue
		}
		symbols = append(symbols, strings.ToUpper(asset)+quoteAsset)
	}
	sort.Strings(symbols)
	return symbols
}

func bestBidPrice(bids []binance.Bid) (float64, error) {
	if len(bids) == 0 {
		return 0, fmt.Errorf("订单薄没有可用买盘")
	}
	price, _, err := parseLevel(bids[0])
	if err != nil {
		return 0, fmt.Errorf("订单薄没有可用买盘: %w", err)
	}
	return price, nil
}

func bestAskPrice(asks []binance.Ask) (float64, error) {
	if len(asks) == 0 {
		return 0, fmt.Errorf("订单薄没有可用卖盘")
	}
	price, _, err := parseLevel(asks[0])
	if err != nil {
		return 0, fmt.Errorf("订单薄没有可用卖盘: %w", err)
	}
	return price, nil
}

// sellableAtPrice 返回限价内买盘可承接的数量与预估成交额。
func sellableAtPrice(bids []binance.Bid, limitPrice, desiredQty float64) (quantity, quote float64, err error) {
	remaining := desiredQty
	for _, level := range bids {
		price, amount, levelErr := parseLevel(level)
		if levelErr != nil {
			return 0, 0, fmt.Errorf("解析买盘档位失败: %w", levelErr)
		}
		if price < limitPrice {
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
		return 0, 0, fmt.Errorf("买盘在限价 %.8f 内没有可成交深度", limitPrice)
	}
	return quantity, quote, nil
}

// buyableAtPrice 返回限价内卖盘可承接的数量与预估成交额。
func buyableAtPrice(asks []binance.Ask, limitPrice, desiredQuote float64) (quantity, quote float64, err error) {
	remaining := desiredQuote
	for _, level := range asks {
		price, amount, levelErr := parseLevel(level)
		if levelErr != nil {
			return 0, 0, fmt.Errorf("解析卖盘档位失败: %w", levelErr)
		}
		if price > limitPrice {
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
		return 0, 0, fmt.Errorf("卖盘在限价 %.8f 内没有可成交深度", limitPrice)
	}
	return quantity, quote, nil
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
