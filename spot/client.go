package spot

import (
	"context"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"binance-spot/store"

	"github.com/adshao/go-binance/v2"
	"github.com/adshao/go-binance/v2/common"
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
// 支持 HMAC / RSA / Ed25519:
//   - API_KEY: 币安 API Key
//   - SECRET_KEY_FILE: PEM 私钥文件路径 (推荐, 用于 Ed25519/RSA)
//   - SECRET_KEY: 裸 HMAC secret 或内联 PEM 私钥
//   - KEY_TYPE: 可选, hmac/rsa/ed25519; 不填时根据私钥格式自动识别
func NewSpotClient() (*Spot, error) {
	apiKey := os.Getenv("API_KEY")
	if apiKey == "" {
		return nil, fmt.Errorf("环境变量 API_KEY 未设置")
	}

	secretKey, err := loadSecretKey()
	if err != nil {
		return nil, err
	}
	if secretKey == "" {
		return nil, fmt.Errorf("环境变量 SECRET_KEY 或 SECRET_KEY_FILE 未设置")
	}

	keyType, err := resolveKeyType(secretKey)
	if err != nil {
		return nil, err
	}

	client := binance.NewClient(apiKey, secretKey)
	client.KeyType = keyType
	log.Printf("使用 %s 密钥签名", keyType)
	return &Spot{Client: client}, nil
}

// loadSecretKey 优先读取 SECRET_KEY_FILE, 否则使用 SECRET_KEY。
func loadSecretKey() (string, error) {
	path := strings.TrimSpace(os.Getenv("SECRET_KEY_FILE"))
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取私钥文件 %s 失败: %w", path, err)
		}
		return string(data), nil
	}
	return os.Getenv("SECRET_KEY"), nil
}

// resolveKeyType 根据 KEY_TYPE 或私钥格式判断签名算法。
func resolveKeyType(secretKey string) (string, error) {
	keyType := strings.ToUpper(strings.TrimSpace(os.Getenv("KEY_TYPE")))
	if keyType == "" {
		return detectKeyType(secretKey)
	}

	switch keyType {
	case common.KeyTypeHmac:
		return common.KeyTypeHmac, nil
	case common.KeyTypeRsa:
		if _, err := common.Rsa(secretKey, "ping"); err != nil {
			return "", fmt.Errorf("RSA 私钥无效: %w", err)
		}
		return common.KeyTypeRsa, nil
	case common.KeyTypeEd25519:
		if _, err := common.Ed25519(secretKey, "ping"); err != nil {
			return "", fmt.Errorf("Ed25519 私钥无效: %w", err)
		}
		return common.KeyTypeEd25519, nil
	default:
		return "", fmt.Errorf("KEY_TYPE 仅支持 hmac/rsa/ed25519, 当前为 %q", keyType)
	}
}

// detectKeyType: 非 PEM 字符串按 HMAC secret 处理; PEM PKCS#8 按私钥类型识别。
func detectKeyType(secretKey string) (string, error) {
	block, _ := pem.Decode([]byte(secretKey))
	if block == nil {
		return common.KeyTypeHmac, nil
	}

	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("解析 PEM 私钥失败: %w", err)
	}
	switch key.(type) {
	case ed25519.PrivateKey:
		return common.KeyTypeEd25519, nil
	case *rsa.PrivateKey:
		return common.KeyTypeRsa, nil
	default:
		return "", fmt.Errorf("不支持的私钥类型 %T", key)
	}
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
