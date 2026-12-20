package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// PositionRecord 是一次再平衡开始时的持仓快照。
type PositionRecord struct {
	Asset        string  `json:"asset"`
	Symbol       string  `json:"symbol"`
	Ratio        float64 `json:"ratio"`
	Free         float64 `json:"free"`
	Locked       float64 `json:"locked"`
	Bid          float64 `json:"bid"`
	Ask          float64 `json:"ask"`
	CurrentValue float64 `json:"current_value"`
	TargetValue  float64 `json:"target_value"`
}

// OrderRecord 是一笔实际提交到交易所的订单。
type OrderRecord struct {
	CreatedAt   time.Time `json:"created_at"`
	Symbol      string    `json:"symbol"`
	Side        string    `json:"side"`
	OrderID     int64     `json:"order_id"`
	LimitPrice  float64   `json:"limit_price"`
	Quantity    float64   `json:"quantity"`
	ExecutedQty float64   `json:"executed_qty"`
	QuoteAmount float64   `json:"quote_amount"`
	Status      string    `json:"status"`
	Error       string    `json:"error,omitempty"`
}

// TotalAssetSymbol 是组合总资产 K 线在 K 线表中的保留 symbol。
const TotalAssetSymbol = "__TOTAL__"

const (
	allocationCandles1s  = "allocation_candles_1s"
	allocationCandles1m  = "allocation_candles_1m"
	allocationCandles15m = "allocation_candles_15m"
	allocationCandles1h  = "allocation_candles_1h"
	allocationCandles4h  = "allocation_candles_4h"
	allocationCandles1d  = "allocation_candles_1d"

	allocationRollupMetaKey = "allocation_rollups_v1"
)

// allocationTableSpec 描述一个 K 线周期表及其保留时长。
// retention 为 0 表示永久保留。
type allocationTableSpec struct {
	table       string
	intervalSec int64
	retention   time.Duration
}

var allocationTableSpecs = []allocationTableSpec{
	{table: allocationCandles1s, intervalSec: 1, retention: 7 * 24 * time.Hour},
	{table: allocationCandles1m, intervalSec: 60, retention: 30 * 24 * time.Hour},
	{table: allocationCandles15m, intervalSec: 900, retention: 180 * 24 * time.Hour},
	{table: allocationCandles1h, intervalSec: 3600, retention: 730 * 24 * time.Hour},
	{table: allocationCandles4h, intervalSec: 14400},
	{table: allocationCandles1d, intervalSec: 86400},
}

// AllocationCandle 是 1 秒精度的组合快照 K 线。
// 普通资产记录占比(百分点)和持仓价值(USDT)的 OHLC;
// 总资产行(Symbol=TotalAssetSymbol)只使用 Value 字段。
type AllocationCandle struct {
	Symbol       string
	Ts           int64
	WeightOpen   float64
	WeightHigh   float64
	WeightLow    float64
	WeightClose  float64
	ValueOpen    float64
	ValueHigh    float64
	ValueLow     float64
	ValueClose   float64
	TargetWeight float64
}

// Recorder 由 spot 包在再平衡过程中调用, 用于持久化运行记录。
type Recorder interface {
	StartRebalance(ctx context.Context, startedAt time.Time) (int64, error)
	RecordSnapshot(ctx context.Context, runID int64, totalValue, usdtBefore float64, positions []PositionRecord) error
	RecordOrder(ctx context.Context, runID int64, order OrderRecord) error
	FinishRebalance(ctx context.Context, runID int64, usdtAfter, buyBudget float64, status, errMsg string) error
}

// Rebalance 是 API 返回的一次完整再平衡记录。
type Rebalance struct {
	ID         int64            `json:"id"`
	StartedAt  string           `json:"started_at"`
	FinishedAt string           `json:"finished_at,omitempty"`
	Status     string           `json:"status"`
	TotalValue float64          `json:"total_value"`
	UsdtBefore float64          `json:"usdt_before"`
	UsdtAfter  float64          `json:"usdt_after"`
	BuyBudget  float64          `json:"buy_budget"`
	Error      string           `json:"error,omitempty"`
	Positions  []PositionRecord `json:"positions"`
	Orders     []OrderRecord    `json:"orders"`
}

// Store 封装 SQLite 持久化。
type Store struct {
	db *sql.DB
}

// Open 打开(或创建)SQLite 数据库并初始化表结构。
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("打开数据库 %s 失败: %w", path, err)
	}
	// SQLite 单写者, 串行化访问以避免 database is locked。
	db.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("执行 %s 失败: %w", pragma, err)
		}
	}

	schema := []string{
		`CREATE TABLE IF NOT EXISTS rebalances (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			started_at TEXT NOT NULL,
			finished_at TEXT,
			status TEXT NOT NULL,
			total_value REAL NOT NULL DEFAULT 0,
			usdt_before REAL NOT NULL DEFAULT 0,
			usdt_after REAL NOT NULL DEFAULT 0,
			buy_budget REAL NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS rebalance_positions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rebalance_id INTEGER NOT NULL REFERENCES rebalances(id) ON DELETE CASCADE,
			asset TEXT NOT NULL,
			symbol TEXT NOT NULL,
			ratio REAL NOT NULL,
			free REAL NOT NULL,
			locked REAL NOT NULL,
			bid REAL NOT NULL,
			ask REAL NOT NULL,
			current_value REAL NOT NULL,
			target_value REAL NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_rebalance_positions_run ON rebalance_positions(rebalance_id);`,
		`CREATE TABLE IF NOT EXISTS orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rebalance_id INTEGER NOT NULL REFERENCES rebalances(id) ON DELETE CASCADE,
			created_at TEXT NOT NULL,
			symbol TEXT NOT NULL,
			side TEXT NOT NULL,
			order_id INTEGER NOT NULL DEFAULT 0,
			limit_price REAL NOT NULL,
			quantity REAL NOT NULL,
			executed_qty REAL NOT NULL DEFAULT 0,
			quote_amount REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_orders_run ON orders(rebalance_id);`,
		`CREATE TABLE IF NOT EXISTS kline_meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
	}
	if err := migrateLegacyAllocationCandles(db); err != nil {
		db.Close()
		return nil, err
	}
	for _, statement := range schema {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化数据库表失败: %w", err)
		}
	}
	for _, spec := range allocationTableSpecs {
		createTable := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			symbol TEXT NOT NULL,
			ts INTEGER NOT NULL,
			weight_open REAL NOT NULL DEFAULT 0,
			weight_high REAL NOT NULL DEFAULT 0,
			weight_low REAL NOT NULL DEFAULT 0,
			weight_close REAL NOT NULL DEFAULT 0,
			value_open REAL NOT NULL DEFAULT 0,
			value_high REAL NOT NULL DEFAULT 0,
			value_low REAL NOT NULL DEFAULT 0,
			value_close REAL NOT NULL DEFAULT 0,
			target_weight REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (symbol, ts)
		);`, spec.table)
		createIndex := fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_ts ON %s(ts);`, spec.table, spec.table)
		if _, err := db.Exec(createTable); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化 K 线表 %s 失败: %w", spec.table, err)
		}
		if _, err := db.Exec(createIndex); err != nil {
			db.Close()
			return nil, fmt.Errorf("创建 K 线时间索引 %s 失败: %w", spec.table, err)
		}
	}
	if err := ensureAllocationRollupTables(db); err != nil {
		db.Close()
		return nil, err
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func (s *Store) StartRebalance(ctx context.Context, startedAt time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO rebalances(started_at, status) VALUES(?, ?)`,
		formatTime(startedAt), "running",
	)
	if err != nil {
		return 0, fmt.Errorf("创建再平衡记录失败: %w", err)
	}
	return result.LastInsertId()
}

func (s *Store) RecordSnapshot(ctx context.Context, runID int64, totalValue, usdtBefore float64, positions []PositionRecord) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务失败: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`UPDATE rebalances SET total_value = ?, usdt_before = ? WHERE id = ?`,
		totalValue, usdtBefore, runID,
	); err != nil {
		return fmt.Errorf("更新再平衡汇总失败: %w", err)
	}

	for _, position := range positions {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO rebalance_positions(
				rebalance_id, asset, symbol, ratio, free, locked, bid, ask, current_value, target_value
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, position.Asset, position.Symbol, position.Ratio, position.Free, position.Locked,
			position.Bid, position.Ask, position.CurrentValue, position.TargetValue,
		); err != nil {
			return fmt.Errorf("写入持仓快照失败: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交持仓快照失败: %w", err)
	}
	return nil
}

func (s *Store) RecordOrder(ctx context.Context, runID int64, order OrderRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO orders(
			rebalance_id, created_at, symbol, side, order_id, limit_price, quantity,
			executed_qty, quote_amount, status, error
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, formatTime(order.CreatedAt), order.Symbol, order.Side, order.OrderID,
		order.LimitPrice, order.Quantity, order.ExecutedQty, order.QuoteAmount,
		order.Status, order.Error,
	)
	if err != nil {
		return fmt.Errorf("写入订单记录失败: %w", err)
	}
	return nil
}

func (s *Store) FinishRebalance(ctx context.Context, runID int64, usdtAfter, buyBudget float64, status, errMsg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE rebalances
		 SET finished_at = ?, status = ?, usdt_after = ?, buy_budget = ?, error = ?
		 WHERE id = ?`,
		formatTime(time.Now().UTC()), status, usdtAfter, buyBudget, errMsg, runID,
	)
	if err != nil {
		return fmt.Errorf("更新再平衡结束状态失败: %w", err)
	}
	return nil
}

// ListRebalances 返回全部再平衡记录, 按开始时间倒序。
func (s *Store) ListRebalances(ctx context.Context) ([]Rebalance, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, started_at, COALESCE(finished_at, ''), status,
		        total_value, usdt_before, usdt_after, buy_budget, error
		 FROM rebalances
		 ORDER BY id DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("查询再平衡记录失败: %w", err)
	}
	defer rows.Close()

	rebalances := make([]Rebalance, 0)
	for rows.Next() {
		var run Rebalance
		if err := rows.Scan(
			&run.ID, &run.StartedAt, &run.FinishedAt, &run.Status,
			&run.TotalValue, &run.UsdtBefore, &run.UsdtAfter, &run.BuyBudget, &run.Error,
		); err != nil {
			return nil, fmt.Errorf("读取再平衡记录失败: %w", err)
		}
		rebalances = append(rebalances, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历再平衡记录失败: %w", err)
	}

	for index := range rebalances {
		positions, err := s.listPositions(ctx, rebalances[index].ID)
		if err != nil {
			return nil, err
		}
		orders, err := s.listOrders(ctx, rebalances[index].ID)
		if err != nil {
			return nil, err
		}
		rebalances[index].Positions = positions
		rebalances[index].Orders = orders
	}
	return rebalances, nil
}

func (s *Store) listPositions(ctx context.Context, runID int64) ([]PositionRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT asset, symbol, ratio, free, locked, bid, ask, current_value, target_value
		 FROM rebalance_positions
		 WHERE rebalance_id = ?
		 ORDER BY id`,
		runID,
	)
	if err != nil {
		return nil, fmt.Errorf("查询持仓快照失败: %w", err)
	}
	defer rows.Close()

	positions := make([]PositionRecord, 0)
	for rows.Next() {
		var position PositionRecord
		if err := rows.Scan(
			&position.Asset, &position.Symbol, &position.Ratio, &position.Free, &position.Locked,
			&position.Bid, &position.Ask, &position.CurrentValue, &position.TargetValue,
		); err != nil {
			return nil, fmt.Errorf("读取持仓快照失败: %w", err)
		}
		positions = append(positions, position)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历持仓快照失败: %w", err)
	}
	return positions, nil
}

func (s *Store) listOrders(ctx context.Context, runID int64) ([]OrderRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT created_at, symbol, side, order_id, limit_price, quantity,
		        executed_qty, quote_amount, status, error
		 FROM orders
		 WHERE rebalance_id = ?
		 ORDER BY id`,
		runID,
	)
	if err != nil {
		return nil, fmt.Errorf("查询订单记录失败: %w", err)
	}
	defer rows.Close()

	orders := make([]OrderRecord, 0)
	for rows.Next() {
		var order OrderRecord
		var createdAt string
		if err := rows.Scan(
			&createdAt, &order.Symbol, &order.Side, &order.OrderID, &order.LimitPrice,
			&order.Quantity, &order.ExecutedQty, &order.QuoteAmount, &order.Status, &order.Error,
		); err != nil {
			return nil, fmt.Errorf("读取订单记录失败: %w", err)
		}
		parsed, err := time.Parse(time.RFC3339Nano, createdAt)
		if err != nil {
			return nil, fmt.Errorf("解析订单时间 %q 失败: %w", createdAt, err)
		}
		order.CreatedAt = parsed
		orders = append(orders, order)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历订单记录失败: %w", err)
	}
	return orders, nil
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// migrateLegacyAllocationCandles 把旧版单表 allocation_candles 重命名为 1 秒表。
func migrateLegacyAllocationCandles(db *sql.DB) error {
	legacy, err := tableExists(db, "allocation_candles")
	if err != nil {
		return fmt.Errorf("检查旧 K 线表失败: %w", err)
	}
	if !legacy {
		return nil
	}
	current, err := tableExists(db, allocationCandles1s)
	if err != nil {
		return fmt.Errorf("检查 K 线表失败: %w", err)
	}
	if current {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE allocation_candles RENAME TO ` + allocationCandles1s); err != nil {
		return fmt.Errorf("迁移旧 K 线表失败: %w", err)
	}
	return nil
}

// ensureAllocationRollupTables 在首次升级到分表结构时从 1 秒表逐级回填所有聚合表。
func ensureAllocationRollupTables(db *sql.DB) error {
	ctx := context.Background()
	var value string
	err := db.QueryRowContext(ctx, `SELECT value FROM kline_meta WHERE key = ?`, allocationRollupMetaKey).Scan(&value)
	if err == nil && value == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("读取 K 线聚合迁移状态失败: %w", err)
	}
	for i := 1; i < len(allocationTableSpecs); i++ {
		source := allocationTableSpecs[i-1].table
		target := allocationTableSpecs[i]
		if err := rebuildAllocationRollupTable(ctx, db, source, target.table, target.intervalSec); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO kline_meta(key, value) VALUES(?, '1')
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		allocationRollupMetaKey,
	); err != nil {
		return fmt.Errorf("保存 K 线聚合迁移状态失败: %w", err)
	}
	return nil
}

// rebuildAllocationRollupTable 按 (symbol, ts) 顺序流式读取源表并重建目标聚合表。
func rebuildAllocationRollupTable(ctx context.Context, db *sql.DB, sourceTable, targetTable string, intervalSec int64) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT symbol, ts,
		weight_open, weight_high, weight_low, weight_close,
		value_open, value_high, value_low, value_close,
		target_weight
		FROM %s ORDER BY symbol, ts`, sourceTable))
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", sourceTable, err)
	}
	candles, err := aggregateAllocationRows(rows, intervalSec)
	rows.Close()
	if err != nil {
		return fmt.Errorf("聚合 %s 到 %s 失败: %w", sourceTable, targetTable, err)
	}
	if len(candles) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始回填聚合表事务失败: %w", err)
	}
	defer tx.Rollback()
	if err := upsertAllocationCandlesInto(ctx, tx, targetTable, candles); err != nil {
		return fmt.Errorf("写入聚合表 %s 失败: %w", targetTable, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交聚合表 %s 失败: %w", targetTable, err)
	}
	return nil
}

// aggregateAllocationRows 把按 (symbol, ts) 升序排列的源行聚合成目标周期 K 线。
func aggregateAllocationRows(rows *sql.Rows, intervalSec int64) ([]AllocationCandle, error) {
	var result []AllocationCandle
	var current *AllocationCandle
	for rows.Next() {
		var c AllocationCandle
		if err := rows.Scan(
			&c.Symbol, &c.Ts,
			&c.WeightOpen, &c.WeightHigh, &c.WeightLow, &c.WeightClose,
			&c.ValueOpen, &c.ValueHigh, &c.ValueLow, &c.ValueClose,
			&c.TargetWeight,
		); err != nil {
			return nil, err
		}
		bucket := (c.Ts / intervalSec) * intervalSec
		if current == nil || current.Symbol != c.Symbol || current.Ts != bucket {
			if current != nil {
				result = append(result, *current)
			}
			current = &AllocationCandle{
				Symbol:       c.Symbol,
				Ts:           bucket,
				WeightOpen:   c.WeightOpen,
				WeightHigh:   c.WeightHigh,
				WeightLow:    c.WeightLow,
				WeightClose:  c.WeightClose,
				ValueOpen:    c.ValueOpen,
				ValueHigh:    c.ValueHigh,
				ValueLow:     c.ValueLow,
				ValueClose:   c.ValueClose,
				TargetWeight: c.TargetWeight,
			}
			continue
		}
		if c.WeightHigh > current.WeightHigh {
			current.WeightHigh = c.WeightHigh
		}
		if c.WeightLow < current.WeightLow {
			current.WeightLow = c.WeightLow
		}
		if c.ValueHigh > current.ValueHigh {
			current.ValueHigh = c.ValueHigh
		}
		if c.ValueLow < current.ValueLow {
			current.ValueLow = c.ValueLow
		}
		current.WeightClose = c.WeightClose
		current.ValueClose = c.ValueClose
		current.TargetWeight = c.TargetWeight
	}
	if current != nil {
		result = append(result, *current)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func upsertAllocationCandlesInto(ctx context.Context, tx *sql.Tx, table string, candles []AllocationCandle) error {
	if len(candles) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, fmt.Sprintf(`INSERT INTO %s(
		symbol, ts,
		weight_open, weight_high, weight_low, weight_close,
		value_open, value_high, value_low, value_close,
		target_weight
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(symbol, ts) DO UPDATE SET
		weight_open = excluded.weight_open, weight_high = excluded.weight_high,
		weight_low = excluded.weight_low, weight_close = excluded.weight_close,
		value_open = excluded.value_open, value_high = excluded.value_high,
		value_low = excluded.value_low, value_close = excluded.value_close,
		target_weight = excluded.target_weight`, table))
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, candle := range candles {
		if _, err := stmt.ExecContext(ctx,
			candle.Symbol, candle.Ts,
			candle.WeightOpen, candle.WeightHigh, candle.WeightLow, candle.WeightClose,
			candle.ValueOpen, candle.ValueHigh, candle.ValueLow, candle.ValueClose,
			candle.TargetWeight,
		); err != nil {
			return err
		}
	}
	return nil
}

// aggregateAllocationRollupsTx 按 1s→1m→15m→1h→4h→1d 链式更新受影响的聚合表。
func aggregateAllocationRollupsTx(ctx context.Context, tx *sql.Tx, minTs, maxTs int64) error {
	sourceTable := allocationCandles1s
	startTs := minTs
	endTs := maxTs + 1
	for i := 1; i < len(allocationTableSpecs); i++ {
		target := allocationTableSpecs[i]
		bucketStart := (startTs / target.intervalSec) * target.intervalSec
		bucketEnd := ((endTs + target.intervalSec - 1) / target.intervalSec) * target.intervalSec
		if bucketEnd <= bucketStart {
			break
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT symbol, ts,
			weight_open, weight_high, weight_low, weight_close,
			value_open, value_high, value_low, value_close,
			target_weight
			FROM %s WHERE ts >= ? AND ts < ? ORDER BY symbol, ts`, sourceTable), bucketStart, bucketEnd)
		if err != nil {
			return fmt.Errorf("读取 %s 聚合源数据失败: %w", sourceTable, err)
		}
		candles, err := aggregateAllocationRows(rows, target.intervalSec)
		rows.Close()
		if err != nil {
			return fmt.Errorf("聚合 %s 到 %s 失败: %w", sourceTable, target.table, err)
		}
		if err := upsertAllocationCandlesInto(ctx, tx, target.table, candles); err != nil {
			return fmt.Errorf("写入 %s 失败: %w", target.table, err)
		}
		sourceTable = target.table
		startTs = bucketStart
		endTs = bucketEnd
	}
	return nil
}

// UpsertAllocationCandles 批量写入或更新 1 秒组合快照 K 线, 并同步更新各级聚合表。
func (s *Store) UpsertAllocationCandles(ctx context.Context, candles []AllocationCandle) error {
	if len(candles) == 0 {
		return nil
	}
	minTs, maxTs := candles[0].Ts, candles[0].Ts
	for _, candle := range candles[1:] {
		if candle.Ts < minTs {
			minTs = candle.Ts
		}
		if candle.Ts > maxTs {
			maxTs = candle.Ts
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始 K 线事务失败: %w", err)
	}
	defer tx.Rollback()

	if err := upsertAllocationCandlesInto(ctx, tx, allocationCandles1s, candles); err != nil {
		return fmt.Errorf("写入 1 秒 K 线失败: %w", err)
	}
	if err := aggregateAllocationRollupsTx(ctx, tx, minTs, maxTs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 K 线写入失败: %w", err)
	}
	return nil
}

func scanAllocationCandles(rows *sql.Rows, symbol string, limit int) ([]AllocationCandle, error) {
	candles := make([]AllocationCandle, 0, limit)
	for rows.Next() {
		candle := AllocationCandle{Symbol: symbol}
		if err := rows.Scan(
			&candle.Ts,
			&candle.WeightOpen, &candle.WeightHigh, &candle.WeightLow, &candle.WeightClose,
			&candle.ValueOpen, &candle.ValueHigh, &candle.ValueLow, &candle.ValueClose,
			&candle.TargetWeight,
		); err != nil {
			return nil, err
		}
		candles = append(candles, candle)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(candles)-1; i < j; i, j = i+1, j-1 {
		candles[i], candles[j] = candles[j], candles[i]
	}
	return candles, nil
}

// ListRecentAllocationCandles 返回指定 symbol 最近的 limit 根 1 秒 K 线, 按时间升序。
func (s *Store) ListRecentAllocationCandles(ctx context.Context, symbol string, limit int) ([]AllocationCandle, error) {
	if limit <= 0 {
		return []AllocationCandle{}, nil
	}
	rows, err := s.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT ts,
		        weight_open, weight_high, weight_low, weight_close,
		        value_open, value_high, value_low, value_close,
		        target_weight
		 FROM %s
		 WHERE symbol = ?
		 ORDER BY ts DESC
		 LIMIT ?`, allocationCandles1s),
		symbol, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询 K 线失败: %w", err)
	}
	defer rows.Close()
	candles, err := scanAllocationCandles(rows, symbol, limit)
	if err != nil {
		return nil, fmt.Errorf("读取 K 线失败: %w", err)
	}
	return candles, nil
}

func allocationTableForInterval(intervalSec int64) (string, bool) {
	for _, spec := range allocationTableSpecs {
		if spec.intervalSec == intervalSec {
			return spec.table, true
		}
	}
	return "", false
}

// ListAggregatedAllocationCandles 返回指定 symbol 最近的 limit 根指定周期 K 线, 按时间升序。
func (s *Store) ListAggregatedAllocationCandles(ctx context.Context, symbol string, intervalSec, limit int) ([]AllocationCandle, error) {
	table, ok := allocationTableForInterval(int64(intervalSec))
	if !ok {
		return nil, fmt.Errorf("无效的 K 线周期: %d", intervalSec)
	}
	if limit <= 0 {
		return []AllocationCandle{}, nil
	}
	rows, err := s.db.QueryContext(ctx,
		fmt.Sprintf(`SELECT ts,
		        weight_open, weight_high, weight_low, weight_close,
		        value_open, value_high, value_low, value_close,
		        target_weight
		 FROM %s
		 WHERE symbol = ?
		 ORDER BY ts DESC
		 LIMIT ?`, table),
		symbol, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询聚合 K 线失败: %w", err)
	}
	defer rows.Close()
	candles, err := scanAllocationCandles(rows, symbol, limit)
	if err != nil {
		return nil, fmt.Errorf("读取聚合 K 线失败: %w", err)
	}
	return candles, nil
}

// EarliestAllocationCandleTs 返回指定周期表中最小的 ts, 无数据时返回 0。
func (s *Store) EarliestAllocationCandleTs(ctx context.Context, intervalSec int) (int64, error) {
	table, ok := allocationTableForInterval(int64(intervalSec))
	if !ok {
		return 0, fmt.Errorf("无效的 K 线周期: %d", intervalSec)
	}
	var ts sql.NullInt64
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT MIN(ts) FROM %s`, table)).Scan(&ts); err != nil {
		return 0, fmt.Errorf("查询最早 K 线时间失败: %w", err)
	}
	if !ts.Valid {
		return 0, nil
	}
	return ts.Int64, nil
}

// UpsertIntervalAllocationCandles 直接写入指定周期表, 用于历史 K 线回填, 不触发链式聚合。
func (s *Store) UpsertIntervalAllocationCandles(ctx context.Context, intervalSec int, candles []AllocationCandle) error {
	if len(candles) == 0 {
		return nil
	}
	if intervalSec == 1 {
		return s.UpsertAllocationCandles(ctx, candles)
	}
	table, ok := allocationTableForInterval(int64(intervalSec))
	if !ok {
		return fmt.Errorf("无效的 K 线周期: %d", intervalSec)
	}
	const batchSize = 1000
	for start := 0; start < len(candles); start += batchSize {
		end := min(start+batchSize, len(candles))
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("开始历史 K 线事务失败: %w", err)
		}
		if err := upsertAllocationCandlesInto(ctx, tx, table, candles[start:end]); err != nil {
			tx.Rollback()
			return fmt.Errorf("写入历史 K 线到 %s 失败: %w", table, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("提交历史 K 线到 %s 失败: %w", table, err)
		}
	}
	return nil
}

// GetKlineMeta 读取 K 线元数据, 不存在时返回空字符串。
func (s *Store) GetKlineMeta(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kline_meta WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取 K 线元数据 %s 失败: %w", key, err)
	}
	return value, nil
}

// SetKlineMeta 写入或更新 K 线元数据。
func (s *Store) SetKlineMeta(ctx context.Context, key, value string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO kline_meta(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	); err != nil {
		return fmt.Errorf("保存 K 线元数据 %s 失败: %w", key, err)
	}
	return nil
}

// PruneAllocationCandles 按各周期保留时长清理过期 K 线数据。
func (s *Store) PruneAllocationCandles(ctx context.Context, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始清理 K 线事务失败: %w", err)
	}
	defer tx.Rollback()
	for i, spec := range allocationTableSpecs {
		if spec.retention <= 0 {
			continue
		}
		// 清理边界对齐到上一级聚合周期, 保证边界附近仍保留完整源数据供聚合重算。
		align := spec.intervalSec
		if i+1 < len(allocationTableSpecs) {
			align = allocationTableSpecs[i+1].intervalSec
		}
		cutoff := now.Add(-spec.retention).Unix()
		cutoff = (cutoff / align) * align
		if cutoff <= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE ts < ?`, spec.table), cutoff); err != nil {
			return fmt.Errorf("清理 %s 过期数据失败: %w", spec.table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 K 线清理失败: %w", err)
	}
	return nil
}

// LatestAllocationCandleTs 返回 1 秒表中最新的秒级时间戳, 无数据时返回 0。
func (s *Store) LatestAllocationCandleTs(ctx context.Context) (int64, error) {
	var ts sql.NullInt64
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT MAX(ts) FROM %s`, allocationCandles1s)).Scan(&ts); err != nil {
		return 0, fmt.Errorf("查询最新 K 线时间失败: %w", err)
	}
	if !ts.Valid {
		return 0, nil
	}
	return ts.Int64, nil
}
