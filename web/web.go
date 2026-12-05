package web

import (
	_ "embed"
	"encoding/json"
	"log"
	"net/http"

	"binance-spot/store"
)

//go:embed index.html
var indexHTML []byte

// Server 提供再平衡记录的只读 API 和单页看板。
type Server struct {
	store *store.Store
}

func New(st *store.Store) *Server {
	return &Server{store: st}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/rebalances", s.handleRebalances)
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
