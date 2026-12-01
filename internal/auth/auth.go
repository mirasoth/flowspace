// Package auth implements flowspace request authentication.
//
// Flowspace uses a pluggable owner model instead of JWT. By default, every
// request resolves to a single owner configured via the FLOWSPACE_OWNER
// environment variable (defaulting to "local"). Callers may override the
// owner per-request with the X-Owner header.
//
// This model intentionally lacks cryptographic verification — it is designed
// for local development, single-tenant deployments, and scenarios where an
// external gateway handles real authentication. For multi-tenant isolation,
// deploy behind a reverse proxy or API gateway that injects a verified
// X-Owner header.
package auth

import (
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// OwnerIDKey is the gin context key carrying the effective owner id.
	OwnerIDKey = "flowspace.ownerId"
	// KindKey is the gin context key carrying the principal kind.
	KindKey = "flowspace.kind"
	// OwnerHeader is the HTTP header name used to override the default owner.
	OwnerHeader = "X-Owner"
)

// PrincipalKind identifies the authenticated principal type.
type PrincipalKind string

const (
	KindUser    PrincipalKind = "user"
	KindService PrincipalKind = "service"
)

// OwnerResolver resolves the effective owner id for a request.
// The default implementation checks the X-Owner header first, then falls
// back to a configured default owner.
type OwnerResolver struct {
	defaultOwner string
}

// NewOwnerResolver creates an owner resolver with the given default owner.
func NewOwnerResolver(defaultOwner string) *OwnerResolver {
	if strings.TrimSpace(defaultOwner) == "" {
		defaultOwner = "local"
	}
	return &OwnerResolver{defaultOwner: defaultOwner}
}

// Resolve returns the effective owner id for the request.
func (r *OwnerResolver) Resolve(c *gin.Context) string {
	if h := strings.TrimSpace(c.GetHeader(OwnerHeader)); h != "" {
		return h
	}
	return r.defaultOwner
}

// Middleware sets the owner id and principal kind on the gin context for
// every request. Unlike the JWT-based gateway verifier, this middleware
// never rejects requests — it trusts the X-Owner header as-is.
func Middleware(resolver *OwnerResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if resolver == nil {
			c.Set(KindKey, string(KindUser))
			c.Set(OwnerIDKey, "local")
			c.Next()
			return
		}
		c.Set(KindKey, string(KindUser))
		c.Set(OwnerIDKey, resolver.Resolve(c))
		c.Next()
	}
}

// OwnerID extracts the effective owner id from the request context.
func OwnerID(c *gin.Context) string {
	v, _ := c.Get(OwnerIDKey)
	ownerID, _ := v.(string)
	return ownerID
}

// Kind extracts the authenticated principal kind.
func Kind(c *gin.Context) PrincipalKind {
	v, _ := c.Get(KindKey)
	kind, _ := v.(string)
	return PrincipalKind(kind)
}
