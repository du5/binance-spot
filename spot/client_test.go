package spot

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adshao/go-binance/v2"
	"github.com/adshao/go-binance/v2/common"
)

func testEd25519PrivateKeyPEM(t *testing.T) string {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestResolveKeyType(t *testing.T) {
	ed25519PEM := testEd25519PrivateKeyPEM(t)

	t.Run("hmac auto", func(t *testing.T) {
		t.Setenv("KEY_TYPE", "")
		got, err := resolveKeyType("plain-hmac-secret")
		if err != nil {
			t.Fatalf("resolveKeyType: %v", err)
		}
		if got != common.KeyTypeHmac {
			t.Fatalf("key type = %q, want %q", got, common.KeyTypeHmac)
		}
	})

	t.Run("ed25519 auto", func(t *testing.T) {
		t.Setenv("KEY_TYPE", "")
		got, err := resolveKeyType(ed25519PEM)
		if err != nil {
			t.Fatalf("resolveKeyType: %v", err)
		}
		if got != common.KeyTypeEd25519 {
			t.Fatalf("key type = %q, want %q", got, common.KeyTypeEd25519)
		}
	})

	t.Run("ed25519 explicit", func(t *testing.T) {
		t.Setenv("KEY_TYPE", "ed25519")
		got, err := resolveKeyType(ed25519PEM)
		if err != nil {
			t.Fatalf("resolveKeyType: %v", err)
		}
		if got != common.KeyTypeEd25519 {
			t.Fatalf("key type = %q, want %q", got, common.KeyTypeEd25519)
		}
	})

	t.Run("invalid type", func(t *testing.T) {
		t.Setenv("KEY_TYPE", "unknown")
		if _, err := resolveKeyType(ed25519PEM); err == nil {
			t.Fatal("resolveKeyType() error = nil, want error")
		}
	})

	t.Run("invalid ed25519 key", func(t *testing.T) {
		t.Setenv("KEY_TYPE", "ed25519")
		if _, err := resolveKeyType("not-a-pem"); err == nil {
			t.Fatal("resolveKeyType() error = nil, want error")
		}
	})
}

func TestLoadSecretKey(t *testing.T) {
	privatePEM := testEd25519PrivateKeyPEM(t)
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, []byte(privatePEM), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	t.Setenv("SECRET_KEY_FILE", path)
	t.Setenv("SECRET_KEY", "inline-secret")
	got, err := loadSecretKey()
	if err != nil {
		t.Fatalf("loadSecretKey: %v", err)
	}
	if got != privatePEM {
		t.Fatal("loadSecretKey did not read SECRET_KEY_FILE")
	}

	t.Setenv("SECRET_KEY_FILE", "")
	t.Setenv("SECRET_KEY", "inline-secret")
	got, err = loadSecretKey()
	if err != nil {
		t.Fatalf("loadSecretKey: %v", err)
	}
	if got != "inline-secret" {
		t.Fatalf("loadSecretKey = %q, want inline-secret", got)
	}
}

func TestEd25519RequestSignature(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, privatePEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	t.Setenv("API_KEY", "test-api-key")
	t.Setenv("SECRET_KEY_FILE", path)
	t.Setenv("SECRET_KEY", "")
	t.Setenv("KEY_TYPE", "ed25519")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/account" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("X-MBX-APIKEY"); got != "test-api-key" {
			t.Errorf("X-MBX-APIKEY = %q, want test-api-key", got)
		}

		raw := r.URL.RawQuery
		parts := strings.SplitN(raw, "&signature=", 2)
		if len(parts) != 2 {
			t.Errorf("request has no signature: %q", raw)
			http.Error(w, "missing signature", http.StatusBadRequest)
			return
		}
		signature, err := base64.StdEncoding.DecodeString(r.URL.Query().Get("signature"))
		if err != nil {
			t.Errorf("decode signature: %v", err)
			http.Error(w, "bad signature", http.StatusBadRequest)
			return
		}
		if !ed25519.Verify(publicKey, []byte(parts[0]), signature) {
			t.Errorf("Ed25519 signature verification failed")
			http.Error(w, "signature mismatch", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"balances":[]}`)
	}))
	defer server.Close()

	client, err := NewSpotClient()
	if err != nil {
		t.Fatalf("NewSpotClient: %v", err)
	}
	client.BaseURL = server.URL
	client.HTTPClient = server.Client()

	if _, err := client.NewGetAccountService().Do(context.Background()); err != nil {
		t.Fatalf("signed request: %v", err)
	}
}

func TestNewReadOnlySpotClient(t *testing.T) {
	privatePEM := testEd25519PrivateKeyPEM(t)
	path := filepath.Join(t.TempDir(), "readonly.pem")
	if err := os.WriteFile(path, []byte(privatePEM), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	t.Setenv("READONLY_API_KEY", "readonly-api-key")
	t.Setenv("READONLY_SECRET_KEY_FILE", path)
	t.Setenv("READONLY_SECRET_KEY", "")
	t.Setenv("READONLY_KEY_TYPE", "")
	t.Setenv("API_KEY", "")
	t.Setenv("SECRET_KEY", "")
	t.Setenv("SECRET_KEY_FILE", "")

	client, err := NewReadOnlySpotClient()
	if err != nil {
		t.Fatalf("NewReadOnlySpotClient: %v", err)
	}
	if client.KeyType != common.KeyTypeEd25519 {
		t.Fatalf("KeyType = %q, want %q", client.KeyType, common.KeyTypeEd25519)
	}
}

func TestReadOnlySpotClientBlocksWrites(t *testing.T) {
	privatePEM := testEd25519PrivateKeyPEM(t)
	path := filepath.Join(t.TempDir(), "readonly.pem")
	if err := os.WriteFile(path, []byte(privatePEM), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	t.Setenv("READONLY_API_KEY", "readonly-api-key")
	t.Setenv("READONLY_SECRET_KEY_FILE", path)
	t.Setenv("READONLY_SECRET_KEY", "")
	t.Setenv("READONLY_KEY_TYPE", "ed25519")

	orderRequested := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/account":
			fmt.Fprint(w, `{"balances":[{"asset":"USDT","free":"10","locked":"0"}]}`)
		case "/api/v3/order":
			orderRequested = true
			fmt.Fprint(w, `{"symbol":"BTCUSDT","orderId":1,"status":"FILLED"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := NewReadOnlySpotClient()
	if err != nil {
		t.Fatalf("NewReadOnlySpotClient: %v", err)
	}
	client.BaseURL = server.URL

	balances, err := client.Balances(context.Background())
	if err != nil {
		t.Fatalf("Balances: %v", err)
	}
	if balances["USDT"].Free != 10 {
		t.Fatalf("USDT balance = %#v, want free 10", balances["USDT"])
	}

	_, err = client.NewCreateOrderService().
		Symbol("BTCUSDT").
		Side(binance.SideTypeBuy).
		Type(binance.OrderTypeMarket).
		Quantity("1").
		Do(context.Background())
	if err == nil {
		t.Fatal("read-only client should reject order request")
	}
	if orderRequested {
		t.Fatal("order request should not reach the server")
	}
}

func TestNewSpotClientEd25519(t *testing.T) {
	privatePEM := testEd25519PrivateKeyPEM(t)
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, []byte(privatePEM), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	t.Setenv("API_KEY", "test-api-key")
	t.Setenv("SECRET_KEY_FILE", path)
	t.Setenv("SECRET_KEY", "")
	t.Setenv("KEY_TYPE", "")

	client, err := NewSpotClient()
	if err != nil {
		t.Fatalf("NewSpotClient: %v", err)
	}
	if client.KeyType != common.KeyTypeEd25519 {
		t.Fatalf("KeyType = %q, want %q", client.KeyType, common.KeyTypeEd25519)
	}
}
