package store

import (
	"context"
	"database/sql"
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
	}
	for _, statement := range schema {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化数据库表失败: %w", err)
		}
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
