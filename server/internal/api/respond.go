package api

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

// MachineCode maps an HTTP status to the stable, machine-readable error code
// published in the OpenAPI Error envelope. One status maps to exactly one code.
func MachineCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_argument"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	case http.StatusTooManyRequests:
		return "too_many_requests"
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	case http.StatusInternalServerError:
		return "internal"
	default:
		return "error"
	}
}

// RespondError is the single JSON error exit for every /v1 handler. The body
// keeps the historical {code, message} fields and adds optional, stable
// machine-readable fields (additive evolution only).
func RespondError(c *gin.Context, status int, code, message string) {
	if code == "" {
		code = MachineCode(status)
	}
	body := gin.H{
		"code":    status,
		"message": message,
		"error":   code,
	}
	if rid := c.GetString(RequestIDKey); rid != "" {
		body["request_id"] = rid
	}
	c.JSON(status, body)
}

// LogInternalError records internal failure detail server-side only. It must
// never be used to build a client-facing message: DSNs, filesystem paths and
// driver errors stay in the logs.
func LogInternalError(err error) {
	log.Printf("[flowspace] internal error: %v", err)
}
