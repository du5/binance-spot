package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
	"net/http"

	"binance-spot/store"
)

//go:embed index.html
var indexHTML []byte

// RebalanceReader 是看板需要的只读查询接口; 不暴露任何写入方法。
type RebalanceReader interface {
	ListRebalances(ctx context.Context) ([]store.Rebalance, error)
}

// CandleReader 是 K 线页需要的只读历史查询接口。
type CandleReader interface {
	ListAggregatedAllocationCandles(ctx context.Context, symbol string, intervalSec, limit int) ([]store.AllocationCandle, error)
}

// DataReader 是看板与 K 线页的只读数据源。
type DataReader interface {
	RebalanceReader
	CandleReader
}

// Server 提供再平衡记录、K 线历史等只读 API 和单页看板。
type Server struct {
	store DataReader
}

func New(st DataReader) *Server {
	return &Server{store: st}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/rebalances", s.handleRebalances)
	mux.HandleFunc("/api/kline", s.handleKlineAPI)
	mux.HandleFunc("/kline", s.handleKline)
	mux.HandleFunc("/kline/", s.handleKline)
	mux.HandleFunc("/", s.handleIndex)
	return mux
}

func (s *Server) handleRebalances(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rebalances, err := s.store.ListRebalances(r.Context())
	if err != nil {
		log.Printf("查询再平衡数据失败: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rebalances)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(indexHTML)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("写入 JSON 响应失败: %v", err)
	}
}
