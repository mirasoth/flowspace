package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	// RequestIDKey is the gin context key carrying the correlation id.
	RequestIDKey = "flowspace.requestId"
	// RequestIDHeader is the request/response header for the correlation id.
	RequestIDHeader = "X-Request-Id"
)

const allowedMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
const allowedHeaders = "Content-Type, X-Owner, X-Request-Id"

// requestIDMiddleware assigns a correlation id to every request. A caller may
// supply one, but it is sanitized to a short opaque token so it can never be
// used for header/log injection. The id appears in error bodies and logs.
func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := sanitizeRequestID(c.GetHeader(RequestIDHeader))
		if rid == "" {
			rid = uuid.NewString()
		}
		c.Set(RequestIDKey, rid)
		c.Header(RequestIDHeader, rid)
		c.Next()
	}
}

func sanitizeRequestID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 128 {
		return ""
	}
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return ""
	}
	return raw
}

// NewCORSMiddleware builds an allowlist-only CORS middleware scoped to the
// versioned API prefix. An empty list returns nil (CORS disabled). Wildcards,
// credentials, arbitrary paths and reflected origins are never allowed.
func NewCORSMiddleware(rawOrigins, apiPrefix string) (gin.HandlerFunc, error) {
	allowed := map[string]struct{}{}
	for _, raw := range strings.Split(rawOrigins, ",") {
		origin := strings.TrimSpace(raw)
		if origin == "" {
			continue
		}
		if origin == "*" {
			return nil, fmt.Errorf("wildcard CORS origin is not allowed; list exact origins")
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("invalid CORS origin %q: expected scheme://host", origin)
		}
		allowed[strings.TrimRight(origin, "/")] = struct{}{}
	}
	if len(allowed) == 0 {
		return nil, nil
	}

	return func(c *gin.Context) {
		// CORS headers are only ever emitted for the versioned API, never for
		// /healthz or any other non-contract path.
		if !strings.HasPrefix(c.Request.URL.Path, apiPrefix) {
			c.Next()
			return
		}
		origin := c.GetHeader("Origin")
		if origin == "" {
			c.Next()
			return
		}
		if _, ok := allowed[origin]; !ok {
			// Never reflect an unlisted Origin. The request still proceeds:
			// non-browser clients are unaffected by browser CORS policy.
			c.Next()
			return
		}
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Vary", "Origin")
		c.Header("Access-Control-Allow-Methods", allowedMethods)
		c.Header("Access-Control-Allow-Headers", allowedHeaders)
		c.Header("Access-Control-Max-Age", "600")
		// Deliberately no Access-Control-Allow-Credentials: the API uses no
		// cookies, so credentialed wildcard combinations can never arise.
		if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
			c.Status(http.StatusNoContent)
			c.Abort()
			return
		}
		c.Next()
	}, nil
}
