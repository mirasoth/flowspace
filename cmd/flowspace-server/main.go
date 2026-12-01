// flowspace-server: the flowspace control plane.
//
// Isolated cloud workspaces for agent execution: workspace metadata in
// PostgreSQL, workspace files on S3-compatible object storage, and agent
// sessions driven over ACP (flowjet).
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/api"
	"github.com/mirasoth/flowspace/internal/auth"
	"github.com/mirasoth/flowspace/internal/config"
	"github.com/mirasoth/flowspace/internal/memory"
	"github.com/mirasoth/flowspace/internal/objectstore"
	"github.com/mirasoth/flowspace/internal/server"
	"github.com/mirasoth/flowspace/internal/session"
	"github.com/mirasoth/flowspace/internal/store"
	"github.com/mirasoth/flowspace/internal/version"
	"github.com/mirasoth/flowspace/internal/web"
)

func main() {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("[flowspace] store: %v", err)
	}
	defer st.Close()

	resolver := auth.NewOwnerResolver(cfg.Owner)
	log.Printf("[flowspace] owner model auth enabled (default=%s)", cfg.Owner)
	basePath := normalizeBasePath(cfg.BasePath)

	files, err := objectstore.New(ctx, objectstore.Options{
		Endpoint:     cfg.S3Endpoint,
		AccessKey:    cfg.S3AccessKey,
		SecretKey:    cfg.S3SecretKey,
		Bucket:       cfg.S3Bucket,
		UseSSL:       cfg.S3UseSSL,
		Region:       cfg.S3Region,
		BucketLookup: cfg.S3BucketLookup,
	})
	if err != nil {
		log.Fatalf("[flowspace] objectstore: %v", err)
	}

	sessions := session.NewManager(st, session.Config{
		AgentURL:           cfg.AcpAgentURL,
		QueryTimeout:       cfg.AcpQueryTimeout,
		MaxConcurrentTurns: cfg.MaxConcurrentTurns,
	})

	// Vector memory: OpenAI-compatible embedding provider → pgvector.
	var mem *memory.Service
	if cfg.EmbeddingBaseURL != "" {
		embedCfg := memory.EmbeddingConfig{
			BaseURL: cfg.EmbeddingBaseURL,
			APIKey:  cfg.EmbeddingAPIKey,
			Model:   cfg.EmbeddingModel,
			Dims:    cfg.EmbeddingDims,
		}
		if err := st.EnsureVectorIndex(ctx, embedCfg.Dims); err != nil {
			log.Printf("[flowspace] vector index: %v (search will use sequential scan)", err)
		}
		mem = memory.NewService(st, memory.NewEmbeddingClient(embedCfg))
		sessions.SetTurnFinishedObserver(func(workspaceID, sessionID string, info session.TurnFinishInfo) {
			idxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_ = mem.IndexSession(idxCtx, workspaceID, sessionID)
		})
		log.Printf("[flowspace] vector memory enabled (model=%s dims=%d)", embedCfg.Model, embedCfg.Dims)
	} else {
		mem = memory.NewService(st, nil)
		log.Printf("[flowspace] vector memory disabled (no FLOWSPACE_EMBEDDING_URL)")
	}

	executor := session.NewExecutor(st, sessions, session.ExecutorConfig{
		WorkerPoolSize: cfg.TaskWorkers,
		ScanInterval:   cfg.TaskScanInterval,
	})
	if err := executor.Start(ctx); err != nil {
		log.Fatalf("[flowspace] executor: %v", err)
	}

	handler := server.New(st, files, sessions, executor, mem, cfg.MaxUploadBytes)

	healthz := func(c *gin.Context) {
		if err := st.Ping(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "version": version.Version})
	}

	router := gin.New()
	router.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		SkipPaths: dedupe([]string{"/healthz", basePath + "/healthz"}),
	}), gin.Recovery())

	// Unauthenticated liveness probe — registered before the auth middleware.
	router.GET("/healthz", healthz)
	if basePath != "" {
		router.GET(basePath+"/healthz", healthz)
	}

	// Optional builtin web dashboard (served at root when enabled).
	if cfg.EnableWeb {
		mountWeb(router)
		log.Printf("[flowspace] web dashboard enabled at /")
	}

	router.Use(auth.Middleware(resolver))
	api.RegisterHandlers(router, handler, basePath)

	srv := &http.Server{Addr: cfg.Addr, Handler: router, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("[flowspace] listening on %s (agent=%s, bucket=%s)", cfg.Addr, cfg.AcpAgentURL, cfg.S3Bucket)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[flowspace] serve: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("[flowspace] shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("[flowspace] shutdown: %v", err)
	}
	executor.Stop()
	sessions.Broadcaster().CloseAll()
}

// mountWeb registers the embedded web dashboard at the root path.
func mountWeb(router *gin.Engine) {
	assets, err := web.Assets()
	if err != nil {
		log.Printf("[flowspace] web embed error: %v", err)
		return
	}
	fileServer := http.FileServer(http.FS(assets))
	router.GET("/", func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		fileServer.ServeHTTP(c.Writer, c.Request)
	})
	router.GET("/assets/*filepath", func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=3600")
		http.StripPrefix("/assets", http.FileServer(http.FS(assets))).ServeHTTP(c.Writer, c.Request)
	})
}

// normalizeBasePath validates and canonicalizes FLOWSPACE_BASE_PATH: empty
// means root mounting; otherwise it must be a slash-led path without a
// trailing slash (e.g. "/v1/flowspace").
func normalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		log.Fatalf("[flowspace] FLOWSPACE_BASE_PATH must start with '/' (got %q)", p)
	}
	p = strings.TrimRight(p, "/")
	if p == "" || strings.Contains(p, "//") {
		log.Fatalf("[flowspace] invalid FLOWSPACE_BASE_PATH %q", p)
	}
	return p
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
