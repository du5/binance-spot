package tools

import (
	"math"
	"strconv"
	"strings"
)

// FloorToIncrement 向下取整到交易所允许的数量步进。
func FloorToIncrement(value, increment float64) float64 {
	if increment <= 0 {
		return 0
	}
	return math.Floor((value+increment*1e-9)/increment) * increment
}

// CeilToIncrement 向上取整到交易所允许的价格步进。
func CeilToIncrement(value, increment float64) float64 {
	if increment <= 0 {
		return 0
	}
	return math.Ceil((value-increment*1e-9)/increment) * increment
}

// FloorToPrecision 向下取整到指定小数精度。
func FloorToPrecision(value float64, precision int) float64 {
	if precision < 0 {
		return 0
	}
	factor := math.Pow10(precision)
	return math.Floor(value*factor) / factor
}

// IncrementPrecision 返回步进值对应的小数位数, 例如 0.001 -> 3。
func IncrementPrecision(increment float64) int {
	formatted := strconv.FormatFloat(increment, 'f', -1, 64)
	if _, fraction, ok := strings.Cut(formatted, "."); ok {
		return len(strings.TrimRight(fraction, "0"))
	}
	return 0
}

// FormatFloat 按指定小数位数格式化, 用于安全拼接下单参数。
func FormatFloat(value float64, precision int) string {
	return strconv.FormatFloat(value, 'f', precision, 64)
}
