package acp

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDialConnRejectsNonPositiveIdleTimeout(t *testing.T) {
	for _, seconds := range []int64{-1, 0} {
		_, err := DialConn(context.Background(), "ws://127.0.0.1:1/acp", "", "ws1", nil,
			time.Duration(seconds)*time.Second)
		if err == nil || !strings.Contains(err.Error(), "acp idle timeout must be positive") {
			t.Fatalf("budget=%ds: want fail-loud validation error, got %v", seconds, err)
		}
	}
}
