package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadAppliesDefaultsAndNormalizesAssets(t *testing.T) {
	path := writeConfig(t, `{"max_slippage": 0.005, "ratios": {"btc": 40, " ETH ": 60}}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Schedule != DefaultSchedule {
		t.Errorf("Schedule = %q, want %q", cfg.Schedule, DefaultSchedule)
	}
	if cfg.DepthLimit != DefaultDepthLimit {
		t.Errorf("DepthLimit = %d, want %d", cfg.DepthLimit, DefaultDepthLimit)
	}
	if cfg.DBPath != DefaultDBPath {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, DefaultDBPath)
	}
	if cfg.ListenAddr != DefaultListenAddr {
		t.Errorf("ListenAddr = %q, want %q", cfg.ListenAddr, DefaultListenAddr)
	}
	if cfg.Ratios["BTC"] != 40 || cfg.Ratios["ETH"] != 60 {
		t.Errorf("Ratios = %#v, want BTC=40 ETH=60", cfg.Ratios)
	}
}

func TestLoadAllowsUSDTInRatios(t *testing.T) {
	path := writeConfig(t, `{"max_slippage": 0.005, "ratios": {"btc": 40, "usdt": 60}}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Ratios["BTC"] != 40 || cfg.Ratios["USDT"] != 60 {
		t.Errorf("Ratios = %#v, want BTC=40 USDT=60", cfg.Ratios)
	}
}

func TestLoadRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"missing slippage", `{"ratios": {"BTC": 100}}`},
		{"empty ratios", `{"max_slippage": 0.005, "ratios": {}}`},
		{"non-positive ratio", `{"max_slippage": 0.005, "ratios": {"BTC": 0}}`},
		{"symbol instead of asset", `{"max_slippage": 0.005, "ratios": {"BTCUSDT": 100}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, tt.content)); err == nil {
				t.Fatal("Load() error = nil, want error")
			}
		})
	}
}
