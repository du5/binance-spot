package spot

import (
	"context"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"net/http"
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

// NewSpotClient 从环境变量读取交易密钥并创建客户端。
// 支持 HMAC / RSA / Ed25519:
//   - API_KEY: 币安 API Key
//   - SECRET_KEY_FILE: PEM 私钥文件路径 (推荐, 用于 Ed25519/RSA)
//   - SECRET_KEY: 裸 HMAC secret 或内联 PEM 私钥
//   - KEY_TYPE: 可选, hmac/rsa/ed25519; 不填时根据私钥格式自动识别
func NewSpotClient() (*Spot, error) {
	apiKey, secretKey, keyType, _, err := loadCredentials("", "KEY_TYPE", true)
	if err != nil {
		return nil, err
	}

	client := binance.NewClient(apiKey, secretKey)
	client.KeyType = keyType
	log.Printf("使用 %s 密钥签名", keyType)
	return &Spot{Client: client}, nil
}

// NewReadOnlySpotClient 创建仅供看板读取余额的只读客户端。
// 优先使用 READONLY_API_KEY / READONLY_SECRET_KEY[_FILE] / READONLY_KEY_TYPE;
// 未配置时回退到主 API 凭证, 但始终安装只读 HTTP 传输层: 仅允许 GET/HEAD 且路径命中白名单,
// 任何下单、撤单或其它写入请求都会在本地被拒绝。
func NewReadOnlySpotClient() (*Spot, error) {
	apiKey, secretKey, keyType, configured, err := loadCredentials("READONLY_", "READONLY_KEY_TYPE", false)
	if err != nil {
		return nil, err
	}
	if configured {
		log.Printf("看板使用独立只读 API 密钥 (KEY_TYPE=%s)", keyType)
	} else {
		apiKey, secretKey, keyType, _, err = loadCredentials("", "KEY_TYPE", true)
		if err != nil {
			return nil, err
		}
		log.Printf("未配置 READONLY_API_KEY, 看板回退主 API 密钥并启用本地只读传输限制")
	}

	client := binance.NewClient(apiKey, secretKey)
	client.KeyType = keyType
	client.HTTPClient = newReadOnlyHTTPClient(http.DefaultTransport)
	return &Spot{Client: client}, nil
}

// loadCredentials 读取指定前缀的 API 凭证; required 为 true 时缺失 API_KEY 直接报错。
func loadCredentials(prefix, keyTypeEnv string, required bool) (apiKey, secretKey, keyType string, ok bool, err error) {
	apiKey = strings.TrimSpace(os.Getenv(prefix + "API_KEY"))
	if apiKey == "" {
		if required {
			return "", "", "", false, fmt.Errorf("环境变量 %sAPI_KEY 未设置", prefix)
		}
		return "", "", "", false, nil
	}

	secretKey, err = loadSecretKeyFor(prefix)
	if err != nil {
		return "", "", "", false, err
	}
	if secretKey == "" {
		return "", "", "", false, fmt.Errorf("环境变量 %sSECRET_KEY 或 %sSECRET_KEY_FILE 未设置", prefix, prefix)
	}

	keyType, err = resolveKeyTypeFor(secretKey, keyTypeEnv)
	if err != nil {
		return "", "", "", false, err
	}
	return apiKey, secretKey, keyType, true, nil
}

// loadSecretKey 优先读取 SECRET_KEY_FILE, 否则使用 SECRET_KEY。
func loadSecretKey() (string, error) {
	return loadSecretKeyFor("")
}

func loadSecretKeyFor(prefix string) (string, error) {
	path := strings.TrimSpace(os.Getenv(prefix + "SECRET_KEY_FILE"))
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取私钥文件 %s 失败: %w", path, err)
		}
		return string(data), nil
	}
	return os.Getenv(prefix + "SECRET_KEY"), nil
}

// resolveKeyType 根据 KEY_TYPE 或私钥格式判断签名算法。
func resolveKeyType(secretKey string) (string, error) {
	return resolveKeyTypeFor(secretKey, "KEY_TYPE")
}

func resolveKeyTypeFor(secretKey, keyTypeEnv string) (string, error) {
	keyType := strings.ToUpper(strings.TrimSpace(os.Getenv(keyTypeEnv)))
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
		return "", fmt.Errorf("%s 仅支持 hmac/rsa/ed25519, 当前为 %q", keyTypeEnv, keyType)
	}
}

// readOnlyAllowedPaths 是只读客户端允许访问的币安接口路径 (仅 GET/HEAD)。
var readOnlyAllowedPaths = map[string]struct{}{
	"/api/v3/account":           {},
	"/api/v3/exchangeInfo":      {},
	"/api/v3/klines":            {},
	"/api/v3/ticker/bookTicker": {},
	"/api/v3/time":              {},
}

type readOnlyTransport struct {
	base http.RoundTripper
}

func (t readOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return nil, fmt.Errorf("只读客户端拒绝非只读请求: %s %s", req.Method, req.URL.Path)
	}
	if _, ok := readOnlyAllowedPaths[req.URL.Path]; !ok {
		return nil, fmt.Errorf("只读客户端拒绝访问接口: %s %s", req.Method, req.URL.Path)
	}
	return t.base.RoundTrip(req)
}

func newReadOnlyHTTPClient(base http.RoundTripper) *http.Client {
	if base == nil {
		base = http.DefaultTransport
	}
	return &http.Client{Transport: readOnlyTransport{base: base}}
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
