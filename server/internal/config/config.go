// Package config loads flowspace server configuration from environment.
//
// All server environment variables use the FLOWSPACE_ prefix and are declared
// in env.go; this file only maps them onto the typed Config surface.
package config

import (
	"time"
)

// Config carries all flowspace server configuration.
type Config struct {
	// Addr is the HTTP listen address (FLOWSPACE_LISTEN, default :8620).
	Addr string
	// DatabaseURL is the PostgreSQL DSN (FLOWSPACE_DSN).
	DatabaseURL string
	// S3 object storage. A single bucket (default flowspace)
	// holds both user data (workspaces/<wsId>/ content trees) and system
	// data (system/engine/… engine sync state).
	S3Endpoint  string
	S3AccessKey string
	S3SecretKey string
	S3Bucket    string
	S3UseSSL    bool
	S3Region    string
	// S3BucketLookup controls path-style vs virtual-hosted-style addressing.
	// "auto" (default, minio-go auto-detects), "dns" (virtual-hosted-style,
	// required for Tencent COS), "path" (path-style, for MinIO).
	S3BucketLookup string
	// AcpAgentURL is the ACP agent WebSocket endpoint (flowjet).
	AcpAgentURL string
	// AcpQueryTimeout bounds one agent turn.
	AcpQueryTimeout time.Duration
	// AcpIdleTimeout bounds silence on one ACP WebSocket
	// (FLOWSPACE_ACP_IDLE_TIMEOUT). Load() derives it from AcpQueryTimeout
	// when unset and clamps values shorter than AcpQueryTimeout (RFC-001 INV-1).
	AcpIdleTimeout time.Duration
	// MaxConcurrentTurns bounds service-wide in-flight agent turns
	// across sessions and tasks; excess prompts get 429 (0 = unlimited).
	MaxConcurrentTurns int

	// Owner is the default owner id used when no X-Owner header is present
	// (FLOWSPACE_OWNER, default "local").
	Owner string
	// BasePath mounts the API routes under a prefix
	// (FLOWSPACE_BASE_PATH, e.g. /v1/flowspace when served behind a
	// reverse proxy). Empty mounts at the root.
	BasePath string

	// MaxUploadBytes bounds raw upload bodies (default 512 MiB, 0 = unlimited).
	MaxUploadBytes int64
	// HiddenDirs extends the built-in hidden directory list (.workspace,
	// .soothe). Declared by the flowjet plane in the Helm chart as
	// flowjet.hiddenDirs and shared with the server via FLOWSPACE_HIDDEN_DIRS.
	HiddenDirs []string
	// Task executor sizing (FLOWSPACE_TASK_WORKERS / FLOWSPACE_TASK_SCAN_INTERVAL).
	TaskWorkers      int
	TaskScanInterval time.Duration
	// SSEHeartbeat is how often a silent /events stream emits a comment
	// heartbeat (FLOWSPACE_SSE_HEARTBEAT_INTERVAL). It must stay well below
	// any read-idle timeout on the path to the client.
	SSEHeartbeat time.Duration
	// SSEReplayLimit bounds the frames retained per stream key for reconnect
	// replay (FLOWSPACE_SSE_REPLAY_LIMIT). Non-positive disables retention.
	SSEReplayLimit int
	// Embedding provider (OpenAI-compatible /embeddings endpoint) for the
	// vector memory. Empty BaseURL disables vector memory.
	EmbeddingBaseURL string
	EmbeddingAPIKey  string
	EmbeddingModel   string
	// EmbeddingDims pins the pgvector column dimension for the HNSW index
	// (0 = untyped, no index).
	EmbeddingDims int
	// CORSAllowedOrigins is a comma-separated allowlist of browser origins
	// permitted to call /v1 (FLOWSPACE_CORS_ALLOWED_ORIGINS). Empty disables
	// CORS entirely — the API is then origin-agnostic for non-browser clients.
	CORSAllowedOrigins string
}

// Load reads configuration from environment with defaults.
func Load() *Config {
	queryTimeout := Duration(EnvAcpQueryTimeout, 30*time.Minute)
	// A transport deadline shorter than the turn budget would silently kill
	// long silent turns; derive the default from the query budget and clamp
	// explicit values upward (RFC-001 INV-1/INV-4).
	idleTimeout := Duration(EnvAcpIdleTimeout, queryTimeout)
	if idleTimeout < queryTimeout {
		idleTimeout = queryTimeout
	}
	return &Config{
		Addr:               Str(EnvListen, ":8620"),
		DatabaseURL:        Str(EnvDSN, ""),
		S3Endpoint:         Str(EnvS3Endpoint, "127.0.0.1:9000"),
		S3AccessKey:        Str(EnvS3AccessKey, ""),
		S3SecretKey:        Str(EnvS3SecretKey, ""),
		S3Bucket:           Str(EnvS3Bucket, "flowspace"),
		S3UseSSL:           Bool(EnvS3TLSEnabled, false),
		S3Region:           Str(EnvS3Region, ""),
		S3BucketLookup:     Str(EnvS3BucketLookup, "auto"),
		AcpAgentURL:        Str(EnvAcpAgentURL, "ws://127.0.0.1:8618/acp"),
		AcpQueryTimeout:    queryTimeout,
		AcpIdleTimeout:     idleTimeout,
		MaxConcurrentTurns: int(Int64(EnvTurnLimit, 64)),
		Owner:              Str(EnvOwner, "local"),
		BasePath:           Str(EnvBasePath, ""),
		MaxUploadBytes:     Int64(EnvMaxUploadBytes, 512<<20),
		HiddenDirs:         CSV(EnvHiddenDirs),
		TaskWorkers:        int(Int64(EnvTaskWorkers, 4)),
		TaskScanInterval:   Duration(EnvTaskScan, 5*time.Second),
		SSEHeartbeat:       Duration(EnvSSEHeartbeat, 10*time.Second),
		SSEReplayLimit:     int(Int64(EnvSSEReplayLimit, 256)),
		EmbeddingBaseURL:   Str(EnvEmbeddingURL, ""),
		EmbeddingAPIKey:    Str(EnvEmbeddingAPIKey, ""),
		EmbeddingModel:     Str(EnvEmbeddingModel, ""),
		EmbeddingDims:      int(Int64(EnvEmbeddingDims, 0)),
		CORSAllowedOrigins: Str(EnvCORSAllowedOrigins, ""),
	}
}
