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
	defaultKlineInterval = 1
	defaultKlineLimit    = 90
	maxKlineLimit        = 500
	maxKlineRawRows      = 20000
	metricWeight         = "weight"
	metricValue          = "value"
	metricTotal          = "total"
)

var allowedKlineIntervals = map[int]struct{}{
	1:  {},
	2:  {},
	5:  {},
	10: {},
	30: {},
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
	Interval     int               `json:"interval"`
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
	if raw := strings.TrimSpace(r.URL.Query().Get("interval")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "interval 必须是整数"})
			return
		}
		if _, ok := allowedKlineIntervals[parsed]; !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "interval 仅支持 1/2/5/10/30 秒"})
			return
		}
		interval = parsed
	}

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

	rawLimit := limit*interval + interval
	if rawLimit > maxKlineRawRows {
		rawLimit = maxKlineRawRows
	}
	rows, err := s.store.ListRecentAllocationCandles(r.Context(), querySymbol, rawLimit)
	if err != nil {
		log.Printf("查询 K 线失败: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "查询 K 线失败"})
		return
	}

	candles, targetWeight := aggregateAllocationCandles(rows, interval, limit, metric)
	writeJSON(w, http.StatusOK, klineResponse{
		Metric:       metric,
		Symbol:       symbol,
		Interval:     interval,
		TargetWeight: targetWeight,
		Candles:      candles,
	})
}

// aggregateAllocationCandles 把按时间升序的 1 秒组合快照合并成 intervalSec 秒 K 线。
func aggregateAllocationCandles(rows []store.AllocationCandle, intervalSec, limit int, metric string) ([]klineCandleJSON, float64) {
	candles := make([]klineCandleJSON, 0)
	if len(rows) == 0 {
		return candles, 0
	}

	pick := func(row store.AllocationCandle) (o, h, l, c float64) {
		switch metric {
		case metricValue, metricTotal:
			return row.ValueOpen, row.ValueHigh, row.ValueLow, row.ValueClose
		default:
			return row.WeightOpen, row.WeightHigh, row.WeightLow, row.WeightClose
		}
	}

	intervalMs := int64(intervalSec) * 1000
	var current klineCandleJSON
	hasCurrent := false
	targetWeight := 0.0
	for _, row := range rows {
		o, h, l, c := pick(row)
		bucketMs := (row.Ts * 1000 / intervalMs) * intervalMs
		targetWeight = row.TargetWeight
		if !hasCurrent || current.T != bucketMs {
			if hasCurrent {
				candles = append(candles, current)
			}
			current = klineCandleJSON{T: bucketMs, O: o, H: h, L: l, C: c}
			hasCurrent = true
			continue
		}
		if h > current.H {
			current.H = h
		}
		if l < current.L {
			current.L = l
		}
		current.C = c
	}
	if hasCurrent {
		candles = append(candles, current)
	}

	if len(candles) > limit {
		candles = candles[len(candles)-limit:]
	}
	if metric != metricWeight {
		targetWeight = 0
	}
	return candles, targetWeight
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
