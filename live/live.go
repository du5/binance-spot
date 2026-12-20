package live

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"binance-spot/spot"
	"binance-spot/store"

	"github.com/adshao/go-binance/v2"
	"github.com/gorilla/websocket"
)

const (
	balanceRefreshInterval = 30 * time.Second
	broadcastInterval      = 500 * time.Millisecond
	priceReconnectDelay    = 3 * time.Second
	writeTimeout           = 5 * time.Second
	clientSendBuffer       = 8
	quoteAsset             = "USDT"

	candleMaintenanceInterval = 10 * time.Minute
	candlePruneTimeout        = 30 * time.Second
)

// Row 是资产配置表的一行。
type Row struct {
	Asset         string  `json:"asset"`
	Symbol        string  `json:"symbol"`
	TargetWeight  float64 `json:"target_weight"`
	CurrentWeight float64 `json:"current_weight"`
	Deviation     float64 `json:"deviation"` // 当前占比 - 目标占比, 百分点
	Price         float64 `json:"price"`
	Free          float64 `json:"free"`
	Locked        float64 `json:"locked"`
	CurrentValue  float64 `json:"current_value"`
	TargetValue   float64 `json:"target_value"`
	GapValue      float64 `json:"gap_value"` // 当前价值 - 目标价值
}

// Snapshot 是推送给前端的完整实时资产配置快照。
type Snapshot struct {
	UpdatedAt         time.Time `json:"updated_at"`
	TotalValue        float64   `json:"total_value"`
	MaxDeviation      float64   `json:"max_deviation"`
	PricesUpdatedAt   time.Time `json:"prices_updated_at,omitzero"`
	BalancesUpdatedAt time.Time `json:"balances_updated_at,omitzero"`
	Rows              []Row     `json:"rows"`
}

type wsMessage struct {
	Type string    `json:"type"`
	Data *Snapshot `json:"data"`
}

type priceState struct {
	bid       float64
	ask       float64
	updatedAt time.Time
}

type client struct {
	conn      *websocket.Conn
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func (c *client) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

// BalanceReader 是看板需要的最小只读余额接口; 只暴露余额查询, 不提供任何交易能力。
type BalanceReader interface {
	Balances(ctx context.Context) (map[string]spot.AssetBalance, error)
}

// QuoteReader 是可选只读接口; 用于在 WSS 首帧到达前通过 REST 补齐所有交易对的初始盘口。
type QuoteReader interface {
	BookTickers(ctx context.Context, symbols []string) (map[string]spot.PriceQuote, error)
}

// CandleWriter 是实时组合快照写入 K 线及清理过期数据的存储接口。
type CandleWriter interface {
	UpsertAllocationCandles(ctx context.Context, candles []store.AllocationCandle) error
	LatestAllocationCandleTs(ctx context.Context) (int64, error)
	PruneAllocationCandles(ctx context.Context, now time.Time) error
	EarliestAllocationCandleTs(ctx context.Context, intervalSec int) (int64, error)
	UpsertIntervalAllocationCandles(ctx context.Context, intervalSec int, candles []store.AllocationCandle) error
	GetKlineMeta(ctx context.Context, key string) (string, error)
	SetKlineMeta(ctx context.Context, key, value string) error
}

type candleAccum struct {
	bucket                                         int64
	weightOpen, weightHigh, weightLow, weightClose float64
	valueOpen, valueHigh, valueLow, valueClose     float64
	targetWeight                                   float64
}

func newCandleAccum(bucket int64, weight, value, targetWeight float64) *candleAccum {
	return &candleAccum{
		bucket:       bucket,
		weightOpen:   weight,
		weightHigh:   weight,
		weightLow:    weight,
		weightClose:  weight,
		valueOpen:    value,
		valueHigh:    value,
		valueLow:     value,
		valueClose:   value,
		targetWeight: targetWeight,
	}
}

func (a *candleAccum) update(weight, value, targetWeight float64) {
	if weight > a.weightHigh {
		a.weightHigh = weight
	}
	if weight < a.weightLow {
		a.weightLow = weight
	}
	a.weightClose = weight
	if value > a.valueHigh {
		a.valueHigh = value
	}
	if value < a.valueLow {
		a.valueLow = value
	}
	a.valueClose = value
	a.targetWeight = targetWeight
}

func (a *candleAccum) toStore(symbol string) store.AllocationCandle {
	return store.AllocationCandle{
		Symbol:       symbol,
		Ts:           a.bucket,
		WeightOpen:   a.weightOpen,
		WeightHigh:   a.weightHigh,
		WeightLow:    a.weightLow,
		WeightClose:  a.weightClose,
		ValueOpen:    a.valueOpen,
		ValueHigh:    a.valueHigh,
		ValueLow:     a.valueLow,
		ValueClose:   a.valueClose,
		TargetWeight: a.targetWeight,
	}
}

// Service 负责一份共享的币安 bookTicker 订阅、持仓快照计算, 以及向前端 WebSocket 广播。
// 无论多少个页面连接, 后端只维护一份币安订阅; 订阅随服务启动常驻, 无人访问时也持续采集资产 K 线。
type Service struct {
	client BalanceReader
	ratios map[string]float64

	baseCtx context.Context

	mu         sync.RWMutex
	prices     map[string]priceState
	balances   map[string]spot.AssetBalance
	balancesAt time.Time
	pricesAt   time.Time
	snapshot   *Snapshot

	clientsMu    sync.Mutex
	clients      map[*client]struct{}
	streamCancel context.CancelFunc

	candleMu     sync.Mutex
	candleWriter CandleWriter
	candles      map[string]*candleAccum

	upgrader websocket.Upgrader
}

func New(spotClient BalanceReader, ratios map[string]float64) *Service {
	copied := make(map[string]float64, len(ratios))
	for asset, ratio := range ratios {
		copied[strings.ToUpper(strings.TrimSpace(asset))] = ratio
	}
	return &Service{
		client:   spotClient,
		ratios:   copied,
		prices:   make(map[string]priceState),
		balances: make(map[string]spot.AssetBalance),
		clients:  make(map[*client]struct{}),
		candles:  make(map[string]*candleAccum),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  1024,
			WriteBufferSize: 4096,
		},
	}
}

// SetCandleWriter 设置 1 秒 K 线的持久化实现; 传 nil 表示不记录历史。
func (s *Service) SetCandleWriter(writer CandleWriter) {
	s.candleMu.Lock()
	s.candleWriter = writer
	s.candleMu.Unlock()
}

// Start 记录应用上下文, 启动常驻的共享币安订阅, 并在退出时关闭所有前端连接。
func (s *Service) Start(ctx context.Context) {
	s.clientsMu.Lock()
	s.baseCtx = ctx
	s.ensureStreamLocked()
	s.clientsMu.Unlock()

	go func() {
		<-ctx.Done()
		s.closeAllClients()
	}()
}

// ServeWS 升级前端 WebSocket 连接; 复用已有的共享币安订阅。
func (s *Service) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("前端 WebSocket 升级失败: %v", err)
		return
	}

	c := &client{
		conn: conn,
		send: make(chan []byte, clientSendBuffer),
		done: make(chan struct{}),
	}

	s.clientsMu.Lock()
	s.clients[c] = struct{}{}
	s.ensureStreamLocked()
	s.clientsMu.Unlock()

	go c.writeLoop(s)
	go c.readLoop(s)

	s.enqueue(c, s.currentSnapshot())
}

// Snapshot 返回最近一次生成的资产配置快照。
func (s *Service) Snapshot() *Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot
}

func (s *Service) ensureStreamLocked() {
	if s.streamCancel != nil {
		return
	}
	if s.client == nil {
		return
	}

	baseCtx := s.baseCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	streamCtx, cancel := context.WithCancel(baseCtx)
	s.streamCancel = cancel
	lastCandleTs := s.latestCandleTs()

	log.Printf("启动币安行情订阅并开始采集资产 K 线")
	go s.runPriceStream(streamCtx, s.cryptoPriceSymbols(), lastCandleTs)
	go s.runBalanceLoop(streamCtx)
	go s.runBroadcastLoop(streamCtx)
	go s.runMaintenanceLoop(streamCtx)
}

func (s *Service) removeClient(c *client) {
	s.clientsMu.Lock()
	delete(s.clients, c)
	s.clientsMu.Unlock()
	c.close()
}

func (s *Service) closeAllClients() {
	s.clientsMu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.clients = make(map[*client]struct{})
	s.clientsMu.Unlock()
	for _, c := range clients {
		c.close()
	}
}

func (s *Service) cryptoPriceSymbols() []string {
	symbols := make([]string, 0, len(s.ratios))
	for asset := range s.ratios {
		if asset == quoteAsset {
			continue
		}
		symbols = append(symbols, asset+quoteAsset)
	}
	sort.Strings(symbols)
	return symbols
}

func (s *Service) runPriceStream(ctx context.Context, symbols []string, lastCandleTs int64) {
	if len(symbols) == 0 {
		go s.backfillGap(ctx, lastCandleTs)
		return
	}
	restStarted := false
	for {
		if ctx.Err() != nil {
			return
		}
		doneC, stopC, err := binance.WsCombinedBookTickerServe(symbols, s.handleTicker, func(err error) {
			log.Printf("币安行情 WebSocket 错误: %v", err)
		})
		if err != nil {
			log.Printf("连接币安行情 WebSocket 失败, %s 后重试: %v", priceReconnectDelay, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(priceReconnectDelay):
				continue
			}
		}
		log.Printf("已订阅币安 bookTicker: %d 个交易对", len(symbols))
		if !restStarted {
			restStarted = true
			// 先建立 WS 订阅, 再通过 REST 补齐初始盘口、回填停机空档及历史 4h/1d K 线。
			go s.loadInitialPrices(ctx, symbols)
			go s.backfillGap(ctx, lastCandleTs)
			go s.backfillHistoricalCandles(ctx, time.Now())
		}

		select {
		case <-ctx.Done():
			close(stopC)
			return
		case <-doneC:
			log.Printf("币安行情 WebSocket 断开, %s 后重连", priceReconnectDelay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(priceReconnectDelay):
			}
		}
	}
}

// loadInitialPrices 在 WSS 首帧到达前用 REST 盘口补齐初始价格, 避免低活跃交易对长时间无报价。
func (s *Service) loadInitialPrices(ctx context.Context, symbols []string) {
	reader, ok := s.client.(QuoteReader)
	if !ok {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	quotes, err := reader.BookTickers(reqCtx, symbols)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("获取初始盘口失败, 等待 WebSocket 行情补齐: %v", err)
		}
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	for symbol, quote := range quotes {
		if quote.Bid <= 0 || quote.Ask <= 0 {
			continue
		}
		if current, exists := s.prices[symbol]; exists && current.bid > 0 && current.ask > 0 {
			continue
		}
		s.prices[symbol] = priceState{bid: quote.Bid, ask: quote.Ask, updatedAt: now}
	}
	s.mu.Unlock()
}

func (s *Service) handleTicker(event *binance.WsBookTickerEvent) {
	if event == nil {
		return
	}
	bid, err := strconv.ParseFloat(event.BestBidPrice, 64)
	if err != nil || bid <= 0 {
		return
	}
	ask, err := strconv.ParseFloat(event.BestAskPrice, 64)
	if err != nil || ask <= 0 {
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	s.prices[event.Symbol] = priceState{bid: bid, ask: ask, updatedAt: now}
	s.pricesAt = now
	s.mu.Unlock()
}

func (s *Service) runBalanceLoop(ctx context.Context) {
	s.refreshBalances(ctx)
	ticker := time.NewTicker(balanceRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refreshBalances(ctx)
		}
	}
}

func (s *Service) refreshBalances(ctx context.Context) {
	if s.client == nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	balances, err := s.client.Balances(reqCtx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("刷新账户余额失败: %v", err)
		}
		return
	}
	s.mu.Lock()
	s.balances = balances
	s.balancesAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *Service) runBroadcastLoop(ctx context.Context) {
	ticker := time.NewTicker(broadcastInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			snapshot := s.publish()
			s.recordCandles(snapshot, time.Now())
		}
	}
}

func (s *Service) runMaintenanceLoop(ctx context.Context) {
	s.pruneCandles(ctx, time.Now())
	ticker := time.NewTicker(candleMaintenanceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.pruneCandles(ctx, now)
		}
	}
}

func (s *Service) pruneCandles(ctx context.Context, now time.Time) {
	s.candleMu.Lock()
	writer := s.candleWriter
	s.candleMu.Unlock()
	if writer == nil {
		return
	}
	pruneCtx, cancel := context.WithTimeout(ctx, candlePruneTimeout)
	defer cancel()
	if err := writer.PruneAllocationCandles(pruneCtx, now); err != nil && ctx.Err() == nil {
		log.Printf("清理过期 K 线数据失败: %v", err)
	}
}

func (s *Service) publish() *Snapshot {
	snapshot := s.buildSnapshot()
	s.mu.Lock()
	s.snapshot = snapshot
	s.mu.Unlock()

	data, err := json.Marshal(wsMessage{Type: "allocation", Data: snapshot})
	if err != nil {
		log.Printf("编码资产配置快照失败: %v", err)
		return snapshot
	}
	s.broadcast(data)
	return snapshot
}

// recordCandles 把每 500ms 的组合快照聚合成 1 秒 K 线, 跨秒时写入已完成的蜡烛。
// 普通资产记录占比与持仓价值 OHLC, 另用 TotalAssetSymbol 记录组合总资产价值 OHLC。
func (s *Service) recordCandles(snapshot *Snapshot, now time.Time) {
	if snapshot == nil || len(snapshot.Rows) == 0 {
		return
	}
	// 任一资产缺少报价时整轮跳过, 否则总资产会偏低且所有资产占比都会被错误放大。
	for _, row := range snapshot.Rows {
		if row.Symbol == "" || row.Price <= 0 {
			return
		}
	}

	bucket := now.Unix()
	var completed []store.AllocationCandle

	s.candleMu.Lock()
	writer := s.candleWriter
	if writer == nil {
		s.candleMu.Unlock()
		return
	}
	if s.candles == nil {
		s.candles = make(map[string]*candleAccum)
	}

	update := func(key string, weight, value, targetWeight float64) {
		acc := s.candles[key]
		if acc == nil {
			s.candles[key] = newCandleAccum(bucket, weight, value, targetWeight)
			return
		}
		if acc.bucket != bucket {
			completed = append(completed, acc.toStore(key))
			s.candles[key] = newCandleAccum(bucket, weight, value, targetWeight)
			return
		}
		acc.update(weight, value, targetWeight)
	}

	for _, row := range snapshot.Rows {
		update(row.Symbol, row.CurrentWeight, row.CurrentValue, row.TargetWeight)
	}
	if snapshot.TotalValue > 0 {
		update(store.TotalAssetSymbol, 0, snapshot.TotalValue, 0)
	}

	s.candleMu.Unlock()

	if len(completed) > 0 {
		writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := writer.UpsertAllocationCandles(writeCtx, completed); err != nil {
			log.Printf("写入 K 线数据失败: %v", err)
		}
	}
}

func (s *Service) currentSnapshot() *Snapshot {
	if snapshot := s.Snapshot(); snapshot != nil {
		return snapshot
	}
	snapshot := s.buildSnapshot()
	s.mu.Lock()
	s.snapshot = snapshot
	s.mu.Unlock()
	return snapshot
}

func (s *Service) enqueue(c *client, snapshot *Snapshot) {
	data, err := json.Marshal(wsMessage{Type: "allocation", Data: snapshot})
	if err != nil {
		return
	}
	select {
	case <-c.done:
	case c.send <- data:
	default:
	}
}

func (s *Service) broadcast(data []byte) {
	s.clientsMu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.clientsMu.Unlock()

	for _, c := range clients {
		select {
		case <-c.done:
		case c.send <- data:
		default:
		}
	}
}

func (c *client) writeLoop(s *Service) {
	for {
		select {
		case <-c.done:
			return
		case message := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				s.removeClient(c)
				return
			}
		}
	}
}

func (c *client) readLoop(s *Service) {
	c.conn.SetReadLimit(1024)
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			s.removeClient(c)
			return
		}
	}
}

// buildSnapshot 用缓存的余额和最新 bookTicker 计算资产配置与偏离。
func (s *Service) buildSnapshot() *Snapshot {
	s.mu.RLock()
	prices := maps.Clone(s.prices)
	balances := maps.Clone(s.balances)
	pricesAt := s.pricesAt
	balancesAt := s.balancesAt
	s.mu.RUnlock()

	snapshot := &Snapshot{
		UpdatedAt:         time.Now().UTC(),
		PricesUpdatedAt:   pricesAt,
		BalancesUpdatedAt: balancesAt,
		Rows:              make([]Row, 0, len(s.ratios)),
	}
	if balancesAt.IsZero() {
		return snapshot
	}

	weightTotal := 0.0
	for _, ratio := range s.ratios {
		weightTotal += ratio
	}
	if weightTotal <= 0 {
		return snapshot
	}

	type item struct {
		asset, symbol              string
		ratio, price, free, locked float64
	}
	items := make([]item, 0, len(s.ratios))
	totalValue := 0.0
	for asset, ratio := range s.ratios {
		balance := balances[asset]
		if asset == quoteAsset {
			items = append(items, item{asset: asset, symbol: asset, ratio: ratio, price: 1, free: balance.Free, locked: balance.Locked})
			totalValue += balance.Free + balance.Locked
			continue
		}
		symbol := asset + quoteAsset
		price := 0.0
		if state, ok := prices[symbol]; ok && state.bid > 0 && state.ask > 0 {
			price = (state.bid + state.ask) / 2
		}
		items = append(items, item{asset: asset, symbol: symbol, ratio: ratio, price: price, free: balance.Free, locked: balance.Locked})
		totalValue += (balance.Free + balance.Locked) * price
	}
	snapshot.TotalValue = totalValue

	for _, it := range items {
		value := (it.free + it.locked) * it.price
		targetWeight := it.ratio / weightTotal * 100
		currentWeight := 0.0
		targetValue := 0.0
		if totalValue > 0 {
			currentWeight = value / totalValue * 100
			targetValue = totalValue * it.ratio / weightTotal
		}
		deviation := currentWeight - targetWeight
		if math.Abs(deviation) > snapshot.MaxDeviation {
			snapshot.MaxDeviation = math.Abs(deviation)
		}
		snapshot.Rows = append(snapshot.Rows, Row{
			Asset:         it.asset,
			Symbol:        it.symbol,
			TargetWeight:  targetWeight,
			CurrentWeight: currentWeight,
			Deviation:     deviation,
			Price:         it.price,
			Free:          it.free,
			Locked:        it.locked,
			CurrentValue:  value,
			TargetValue:   targetValue,
			GapValue:      value - targetValue,
		})
	}

	sort.Slice(snapshot.Rows, func(i, j int) bool {
		if snapshot.Rows[i].TargetWeight == snapshot.Rows[j].TargetWeight {
			return snapshot.Rows[i].Asset < snapshot.Rows[j].Asset
		}
		return snapshot.Rows[i].TargetWeight > snapshot.Rows[j].TargetWeight
	})
	return snapshot
}
