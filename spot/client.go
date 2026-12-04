package spot

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"

	"binance-spot/store"

	"github.com/adshao/go-binance/v2"
)

// Spot 封装币安现货客户端, 所有交易通过 mu 串行执行。
type Spot struct {
	*binance.Client
	mu       sync.Mutex
	recorder store.Recorder
}

// SetRecorder 设置再平衡记录器; 传 nil 表示不记录。
func (s *Spot) SetRecorder(recorder store.Recorder) {
	s.recorder = recorder
}

// NewSpotClient 从环境变量读取密钥并创建客户端。
func NewSpotClient() (*Spot, error) {
	apiKey := os.Getenv("API_KEY")
	secretKey := os.Getenv("SECRET_KEY")
	if apiKey == "" || secretKey == "" {
		return nil, fmt.Errorf("环境变量 API_KEY / SECRET_KEY 未设置")
	}
	return &Spot{Client: binance.NewClient(apiKey, secretKey)}, nil
}

// TestConnection 验证密钥可用并同步服务器时间。
func (s *Spot) TestConnection(ctx context.Context) error {
	if _, err := s.NewWalletBalanceService().QuoteAsset(quoteAsset).Do(ctx); err != nil {
		return fmt.Errorf("连接币安 API 失败: %w", err)
	}
	offset, err := s.NewSetServerTimeService().Do(ctx)
	if err != nil {
		return fmt.Errorf("同步币安服务器时间失败: %w", err)
	}
	log.Printf("已连接币安 API, 服务器时间偏移 %d ms", offset)
	return nil
}
