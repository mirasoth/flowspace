// Package config — environment table for flowspace.
//
// Rules:
//   - one namespace: every name starts with FLOWSPACE_;
//   - durations are humantime strings with no unit in the name;
//   - booleans are <NOUN>_ENABLED and share one parser;
//   - capacity limits use 0 = unlimited.
//
// No other package may call os.Getenv for server config.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Kind classifies a variable for documentation.
type Kind string

const (
	KindString   Kind = "string"
	KindSecret   Kind = "secret"
	KindURL      Kind = "url"
	KindBool     Kind = "bool"
	KindDuration Kind = "duration"
	KindInt      Kind = "int"
	KindEnum     Kind = "enum"
)

// Var is one row of the component env table.
type Var struct {
	Name     string
	Kind     Kind
	Default  string
	Required bool
	Doc      string
}

// Server configuration names.
const (
	EnvListen = "FLOWSPACE_LISTEN"
	EnvDSN    = "FLOWSPACE_DSN"

	EnvS3Endpoint     = "FLOWSPACE_S3_ENDPOINT"
	EnvS3AccessKey    = "FLOWSPACE_S3_ACCESS_KEY"
	EnvS3SecretKey    = "FLOWSPACE_S3_SECRET_KEY"
	EnvS3Bucket       = "FLOWSPACE_S3_BUCKET"
	EnvS3Region       = "FLOWSPACE_S3_REGION"
	EnvS3TLSEnabled   = "FLOWSPACE_S3_TLS_ENABLED"
	EnvS3BucketLookup = "FLOWSPACE_S3_BUCKET_LOOKUP"

	EnvAcpAgentURL     = "FLOWSPACE_ACP_AGENT_URL"
	EnvAcpQueryTimeout = "FLOWSPACE_ACP_QUERY_TIMEOUT"
	// EnvAcpIdleTimeout bounds silence on the ACP WebSocket. config.Load
	// derives it from the query timeout and never lets it become shorter.
	EnvAcpIdleTimeout = "FLOWSPACE_ACP_IDLE_TIMEOUT"

	EnvOwner              = "FLOWSPACE_OWNER"
	EnvBasePath           = "FLOWSPACE_BASE_PATH"
	EnvCORSAllowedOrigins = "FLOWSPACE_CORS_ALLOWED_ORIGINS"

	EnvMaxUploadBytes = "FLOWSPACE_MAX_UPLOAD_BYTES"
	EnvTurnLimit      = "FLOWSPACE_TURN_LIMIT"
	EnvTaskWorkers    = "FLOWSPACE_TASK_WORKERS"
	EnvTaskScan       = "FLOWSPACE_TASK_SCAN_INTERVAL"
	// EnvSSEHeartbeat bounds silence on the long-lived /events streams.
	EnvSSEHeartbeat = "FLOWSPACE_SSE_HEARTBEAT_INTERVAL"
	// EnvSSEReplayLimit bounds how many frames per stream key are retained
	// for reconnect replay (Last-Event-ID). Non-positive disables retention.
	EnvSSEReplayLimit = "FLOWSPACE_SSE_REPLAY_LIMIT"
	// EnvHiddenDirs extends the built-in hidden directory list (.workspace,
	// .soothe). Comma-separated single path segments; see
	// objectstore.NormalizeHiddenDirs.
	EnvHiddenDirs = "FLOWSPACE_HIDDEN_DIRS"

	EnvEmbeddingURL    = "FLOWSPACE_EMBEDDING_URL"
	EnvEmbeddingAPIKey = "FLOWSPACE_EMBEDDING_API_KEY"
	EnvEmbeddingModel  = "FLOWSPACE_EMBEDDING_MODEL"
	EnvEmbeddingDims   = "FLOWSPACE_EMBEDDING_DIMS"
)

// Test-only names (integration suite; never read by the server binary).
const (
	EnvTestDSN        = "FLOWSPACE_TEST_DSN"
	EnvTestS3Endpoint = "FLOWSPACE_TEST_S3_ENDPOINT"
	EnvTestS3Access   = "FLOWSPACE_TEST_S3_ACCESS_KEY"
	EnvTestS3Secret   = "FLOWSPACE_TEST_S3_SECRET_KEY"
	EnvTestAgentURL   = "FLOWSPACE_TEST_AGENT_URL"
	EnvTestS3Bucket   = "FLOWSPACE_TEST_S3_BUCKET"
)

// Vars is the authoritative table.
var Vars = []Var{
	{EnvListen, KindString, ":8620", false, "HTTP listen address (host:port)"},
	{EnvDSN, KindSecret, "", true, "PostgreSQL DSN (schema is created at startup)"},
	{EnvS3Endpoint, KindString, "127.0.0.1:9000", false, "S3/MinIO endpoint (host:port)"},
	{EnvS3AccessKey, KindSecret, "", false, "S3 access key"},
	{EnvS3SecretKey, KindSecret, "", false, "S3 secret key"},
	{EnvS3Bucket, KindString, "flowspace", false, "single bucket holding workspaces/ and system/engine/"},
	{EnvS3Region, KindString, "", false, "S3 region (empty for MinIO)"},
	{EnvS3TLSEnabled, KindBool, "false", false, "use TLS to the object store"},
	{EnvS3BucketLookup, KindEnum, "auto", false, "bucket lookup style: auto (default), dns (virtual-hosted-style for cloud S3), path (path-style for MinIO)"},
	{EnvAcpAgentURL, KindURL, "ws://127.0.0.1:8618/acp", false, "ACP agent WebSocket endpoint (flowjet)"},
	{EnvAcpQueryTimeout, KindDuration, "30m", false, "per-turn agent timeout"},
	{EnvAcpIdleTimeout, KindDuration, "30m", false, "ACP WebSocket silence budget; never shorter than the per-turn agent timeout"},
	{EnvOwner, KindString, "local", false, "default owner id when X-Owner header is absent"},
	{EnvBasePath, KindString, "", false, "API mount prefix behind a reverse proxy (e.g. /v1/flowspace)"},
	{EnvCORSAllowedOrigins, KindString, "", false, "comma-separated browser origins allowed to call /v1 (empty disables CORS)"},
	{EnvMaxUploadBytes, KindInt, "536870912", false, "raw upload cap in bytes (0 = unlimited)"},
	{EnvTurnLimit, KindInt, "64", false, "service-wide in-flight agent turns (0 = unlimited, excess prompts get 429)"},
	{EnvTaskWorkers, KindInt, "4", false, "task executor workers (must be > 0)"},
	{EnvTaskScan, KindDuration, "5s", false, "task queue scan interval"},
	{EnvSSEHeartbeat, KindDuration, "10s", false, "SSE comment heartbeat interval; must stay below client read-idle timeouts"},
	{EnvHiddenDirs, KindString, "", false, "comma-separated extra hidden directory names (built-ins: .workspace, .soothe)"},
	{EnvEmbeddingURL, KindURL, "", false, "OpenAI-compatible /embeddings base URL (empty disables vector memory)"},
	{EnvEmbeddingAPIKey, KindSecret, "", false, "embeddings API key"},
	{EnvEmbeddingModel, KindString, "", false, "embeddings model id"},
	{EnvEmbeddingDims, KindInt, "0", false, "pgvector column dimension (0 = untyped, no index)"},
	{EnvTestDSN, KindSecret, "", false, "integration-test PostgreSQL DSN"},
	{EnvTestS3Endpoint, KindString, "", false, "integration-test S3 endpoint"},
	{EnvTestS3Access, KindSecret, "", false, "integration-test S3 access key"},
	{EnvTestS3Secret, KindSecret, "", false, "integration-test S3 secret key"},
}

// Str returns the trimmed value or the provided default.
func Str(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// CSV splits a comma-separated variable into trimmed, non-empty entries.
func CSV(name string) []string {
	raw := os.Getenv(name)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Bool parses the vocabulary (1/0, true/false, yes/no, on/off).
func Bool(name string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// Duration parses a humantime string; a bare integer is seconds.
func Duration(name string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return def
}

// Int64 parses a decimal integer. Zero is preserved: callers document whether
// it means "unlimited" or "disabled".
func Int64(name string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return def
	}
	return n
}
