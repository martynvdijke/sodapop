package config

import (
	"testing"
	"time"
)

func TestSessionTTLDefaultsToNinetyDays(t *testing.T) {
	t.Setenv("SESSION_TTL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SessionTTL != DefaultSessionTTL || DefaultSessionTTL != 2160*time.Hour {
		t.Fatalf("SessionTTL = %v, want %v (2160h)", cfg.SessionTTL, DefaultSessionTTL)
	}
}

func TestSessionTTLRejectsInvalidAndNonPositive(t *testing.T) {
	for _, value := range []string{"not-a-duration", "0s", "-1h", "0"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("SESSION_TTL", value)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.SessionTTL != DefaultSessionTTL {
				t.Fatalf("SessionTTL=%q gave %v, want fallback %v", value, cfg.SessionTTL, DefaultSessionTTL)
			}
		})
	}
}

func TestSessionTTLReadsPositiveDuration(t *testing.T) {
	t.Setenv("SESSION_TTL", "48h")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SessionTTL != 48*time.Hour {
		t.Fatalf("SessionTTL = %v, want 48h", cfg.SessionTTL)
	}
}
