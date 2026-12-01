// Package api is the HTTP transport layer for flowspace.
//
// It owns route assembly, middleware, the single JSON error exit, CORS and
// pagination clamping. It depends on the generated ServerInterface only — no
// store, object store, session manager or agent — so contract tests can drive
// the real router with a tiny fake handler.
package api

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/auth"
)

// V1Prefix is the versioned API prefix, relative to any deployment base path.
const V1Prefix = "/v1"

// Options configures the transport layer. It intentionally carries no business
// dependencies: NewRouter only needs a handler implementing ServerInterface.
type Options struct {
	// BasePath mounts every /v1 route under a deployment-specific prefix.
	BasePath string
	// Owner is the default owner id used by the owner resolver.
	Owner string
	// CORSAllowedOrigins is a comma-separated list of exact browser origins.
	// Empty disables CORS entirely (the API is then origin-agnostic).
	CORSAllowedOrigins string
}

// NewRouter assembles the complete HTTP router: logging, recovery, request
// identifiers, optional CORS, unauthenticated health probes, owner resolution,
// and the generated /v1 route table.
func NewRouter(handler gen.ServerInterface, healthz gin.HandlerFunc, opts Options) (*gin.Engine, error) {
	basePath, err := NormalizeBasePath(opts.BasePath)
	if err != nil {
		return nil, err
	}
	cors, err := NewCORSMiddleware(opts.CORSAllowedOrigins, basePath+V1Prefix)
	if err != nil {
		return nil, err
	}

	router := gin.New()
	router.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		SkipPaths: dedupe([]string{"/healthz", basePath + "/healthz"}),
	}), gin.Recovery())
	router.Use(requestIDMiddleware())
	if cors != nil {
		router.Use(cors)
	}

	// Liveness probe: registered before the auth middleware so it stays
	// unauthenticated. It is NOT part of the versioned API contract.
	router.GET("/healthz", healthz)
	if basePath != "" {
		router.GET(basePath+"/healthz", healthz)
	}

	router.Use(auth.Middleware(auth.NewOwnerResolver(opts.Owner)))
	RegisterHandlers(router, handler, basePath)
	return router, nil
}

// RegisterHandlers mounts the generated route table under basePath.
func RegisterHandlers(router gin.IRouter, handler gen.ServerInterface, basePath string) {
	if basePath != "" {
		gen.RegisterHandlersWithOptions(router, handler, gen.GinServerOptions{BaseURL: basePath})
		return
	}
	gen.RegisterHandlers(router, handler)
}

// NormalizeBasePath validates and canonicalizes FLOWSPACE_BASE_PATH: empty
// means root mounting; otherwise it must be a slash-led path without a
// trailing slash (e.g. "/v1/flowspace").
func NormalizeBasePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("FLOWSPACE_BASE_PATH must start with '/' (got %q)", p)
	}
	p = strings.TrimRight(p, "/")
	if p == "" || strings.Contains(p, "//") || strings.Contains(p, "..") {
		return "", fmt.Errorf("invalid FLOWSPACE_BASE_PATH %q", p)
	}
	return p, nil
}

// dedupe removes empty entries and duplicates (keeping the first).
func dedupe(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := paths[:0]
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
