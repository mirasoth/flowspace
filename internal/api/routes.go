// Package api consolidates route registration for the flowspace HTTP server.
//
// RegisterHandlers wires the generated gin ServerInterface handlers onto
// the router, applying the optional base path prefix when configured.
package api

import (
	"github.com/gin-gonic/gin"

	gen "github.com/mirasoth/flowspace/internal/apigen"
)

// RegisterHandlers registers all API routes on the given router, using
// the server handler that implements gen.ServerInterface. When basePath
// is non-empty, routes are mounted under the prefix.
func RegisterHandlers(router gin.IRouter, handler gen.ServerInterface, basePath string) {
	if basePath != "" {
		gen.RegisterHandlersWithOptions(router, handler, gen.GinServerOptions{BaseURL: basePath})
	} else {
		gen.RegisterHandlers(router, handler)
	}
}
