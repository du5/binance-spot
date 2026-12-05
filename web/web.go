package web

import (
	_ "embed"
	"encoding/json"
	"log"
	"net/http"
	"sync"

	"binance-spot/spot"
	"binance-spot/store"
)

//go:embed index.html
var indexHTML []byte

// Server 提供再平衡记录、实时资产配置 API 和单页看板。
type Server struct {
	store      *store.Store
	mu         sync.RWMutex
	allocation *spot.Allocation
}

func New(st *store.Store) *Server {
	return &Server{store: st}
}

// SetAllocation 更新每分钟持仓检查生成的资产配置快照。
func (s *Server) SetAllocation(allocation *spot.Allocation) {
	s.mu.Lock()
	s.allocation = allocation
	s.mu.Unlock()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/rebalances", s.handleRebalances)
	mux.HandleFunc("/api/allocation", s.handleAllocation)
	mux.HandleFunc("/", s.handleIndex)
	return mux
}

func (s *Server) handleAllocation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.mu.RLock()
	allocation := s.allocation
	s.mu.RUnlock()
	if allocation == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "尚未完成首次持仓检查"})
		return
	}
	writeJSON(w, http.StatusOK, allocation)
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
