package session

import (
	"testing"
	"time"
)

func TestDefaultConfigHasPositiveACPSilenceBudget(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ACPIldeTimeout <= 0 {
		t.Fatalf("default ACP silence budget must be positive, got %s", cfg.ACPIldeTimeout)
	}
	if cfg.ACPIldeTimeout < cfg.QueryTimeout {
		t.Fatalf("default ACP silence budget %s is shorter than query budget %s",
			cfg.ACPIldeTimeout, cfg.QueryTimeout)
	}
}

func TestNewManagerRetainsACPSilenceBudget(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ACPIldeTimeout = 24 * time.Hour
	m := NewManager(nil, cfg)
	if m.config.ACPIldeTimeout != 24*time.Hour {
		t.Fatalf("manager budget = %s, want 24h", m.config.ACPIldeTimeout)
	}
}
