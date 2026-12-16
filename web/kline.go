package web

import (
	_ "embed"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"binance-spot/store"
)

//go:embed kline.html
var klineHTML []byte

const (
	defaultKlineInterval = "1m"
	defaultKlineLimit    = 90
	maxKlineLimit        = 500
	metricWeight         = "weight"
	metricValue          = "value"
	metricTotal          = "total"
)

// allowedKlineIntervals 把 API 周期字符串映射为秒数。
var allowedKlineIntervals = map[string]int{
	"1s":  1,
	"1m":  60,
	"15m": 15 * 60,
	"1h":  60 * 60,
	"4h":  4 * 60 * 60,
	"1d":  24 * 60 * 60,
}

type klineCandleJSON struct {
	T int64   `json:"t"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
}

type klineResponse struct {
	Metric       string            `json:"metric"`
	Symbol       string            `json:"symbol,omitempty"`
	Interval     string            `json:"interval"`
	TargetWeight float64           `json:"target_weight,omitempty"`
	Candles      []klineCandleJSON `json:"candles"`
}

// handleKlineAPI 返回资产配置/持仓/总资产最近 limit 根指定周期的 K 线(由 1 秒快照聚合)。
// metric: weight=资产占比(%), value=持仓价值(USDT), total=组合总资产(USDT, 不需要 symbol)。
func (s *Server) handleKlineAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	metric := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("metric")))
	if metric == "" {
		metric = metricWeight
	}
	if metric != metricWeight && metric != metricValue && metric != metricTotal {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "metric 仅支持 weight/value/total"})
		return
	}

	symbol := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("symbol")))
	querySymbol := symbol
	if metric == metricTotal {
		querySymbol = store.TotalAssetSymbol
	} else if symbol == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "symbol 不能为空"})
		return
	}

	interval := defaultKlineInterval
	if raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("interval"))); raw != "" {
		if _, ok := allowedKlineIntervals[raw]; !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "interval 仅支持 1s/1m/15m/1h/4h/1d"})
			return
		}
		interval = raw
	}
	intervalSec := allowedKlineIntervals[interval]

	limit := defaultKlineLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > maxKlineLimit {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": fmt.Sprintf("limit 必须在 1-%d 之间", maxKlineLimit),
			})
			return
		}
		limit = parsed
	}

	rows, err := s.store.ListAggregatedAllocationCandles(r.Context(), querySymbol, intervalSec, limit)
	if err != nil {
		log.Printf("查询 K 线失败: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "查询 K 线失败"})
		return
	}

	candles := make([]klineCandleJSON, 0, len(rows))
	targetWeight := 0.0
	for _, row := range rows {
		candle := klineCandleJSON{T: row.Ts * 1000}
		if metric == metricWeight {
			candle.O, candle.H, candle.L, candle.C = row.WeightOpen, row.WeightHigh, row.WeightLow, row.WeightClose
			targetWeight = row.TargetWeight
		} else {
			candle.O, candle.H, candle.L, candle.C = row.ValueOpen, row.ValueHigh, row.ValueLow, row.ValueClose
		}
		candles = append(candles, candle)
	}
	if metric != metricWeight {
		targetWeight = 0
	}
	writeJSON(w, http.StatusOK, klineResponse{
		Metric:       metric,
		Symbol:       symbol,
		Interval:     interval,
		TargetWeight: targetWeight,
		Candles:      candles,
	})
}

func (s *Server) handleKline(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(klineHTML)
}
