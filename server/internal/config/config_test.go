package config

import (
	"testing"
	"time"
)

// TestLoadACPSilenceBudget pins RFC-001 INV-1/INV-4: the ACP WebSocket
// deadline can extend, but never truncate, the per-turn query budget.
func TestLoadACPSilenceBudget(t *testing.T) {
	cases := []struct {
		name      string
		query     string
		idle      string
		wantQuery time.Duration
		wantIdle  time.Duration
	}{
		{"defaults", "", "", 30 * time.Minute, 30 * time.Minute},
		{"derived from long query", "24h", "", 24 * time.Hour, 24 * time.Hour},
		{"clamped when shorter", "30m", "5m", 30 * time.Minute, 30 * time.Minute},
		{"honoured when longer", "30m", "2h", 30 * time.Minute, 2 * time.Hour},
		{"invalid falls back", "30m", "garbage", 30 * time.Minute, 30 * time.Minute},
		{"bare seconds", "600", "900", 10 * time.Minute, 15 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvAcpQueryTimeout, tc.query)
			t.Setenv(EnvAcpIdleTimeout, tc.idle)
			cfg := Load()
			if cfg.AcpQueryTimeout != tc.wantQuery {
				t.Fatalf("AcpQueryTimeout = %s, want %s", cfg.AcpQueryTimeout, tc.wantQuery)
			}
			if cfg.AcpIdleTimeout != tc.wantIdle {
				t.Fatalf("AcpIdleTimeout = %s, want %s", cfg.AcpIdleTimeout, tc.wantIdle)
			}
			if cfg.AcpIdleTimeout < cfg.AcpQueryTimeout {
				t.Fatalf("ACP silence budget %s is shorter than query budget %s",
					cfg.AcpIdleTimeout, cfg.AcpQueryTimeout)
			}
		})
	}
}

func TestACPIldeTimeoutIsDeclaredInEnvTable(t *testing.T) {
	for _, v := range Vars {
		if v.Name == EnvAcpIdleTimeout {
			if v.Kind != KindDuration || v.Default != "30m" {
				t.Fatalf("unexpected env table row: %+v", v)
			}
			return
		}
	}
	t.Fatalf("%s missing from the authoritative Vars table", EnvAcpIdleTimeout)
}
