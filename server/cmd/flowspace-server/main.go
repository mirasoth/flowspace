// flowspace-server: the flowspace control plane.
//
// Isolated cloud workspaces for agent execution: workspace metadata in
// PostgreSQL, workspace files on S3-compatible object storage, and agent
// sessions driven over ACP (flowjet). The process serves the versioned /v1
// API only — the web/ reference UI is a separate, optional consumer.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/api"
	"github.com/mirasoth/flowspace/internal/config"
	"github.com/mirasoth/flowspace/internal/memory"
	"github.com/mirasoth/flowspace/internal/objectstore"
	"github.com/mirasoth/flowspace/internal/server"
	"github.com/mirasoth/flowspace/internal/service"
	"github.com/mirasoth/flowspace/internal/session"
	"github.com/mirasoth/flowspace/internal/store"
	"github.com/mirasoth/flowspace/internal/version"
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

	log.Printf("[flowspace] owner model auth enabled (default=%s)", cfg.Owner)

	files, err := objectstore.New(ctx, objectstore.Options{
		Endpoint:     cfg.S3Endpoint,
		AccessKey:    cfg.S3AccessKey,
		SecretKey:    cfg.S3SecretKey,
		Bucket:       cfg.S3Bucket,
		UseSSL:       cfg.S3UseSSL,
		Region:       cfg.S3Region,
		BucketLookup: cfg.S3BucketLookup,
		HiddenDirs:   cfg.HiddenDirs,
	})
	if err != nil {
		log.Fatalf("[flowspace] objectstore: %v", err)
	}

	sessions := session.NewManager(st, session.Config{
		AgentURL:           cfg.AcpAgentURL,
		QueryTimeout:       cfg.AcpQueryTimeout,
		ACPIldeTimeout:     cfg.AcpIdleTimeout,
		MaxConcurrentTurns: cfg.MaxConcurrentTurns,
		HiddenDirs:         cfg.HiddenDirs,
		SSEReplayLimit:     cfg.SSEReplayLimit,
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
		log.Printf("[flowspace] vector memory enabled (model=%s dims=%d)", embedCfg.Model, embedCfg.Dims)
	} else {
		mem = memory.NewService(st, nil)
		log.Printf("[flowspace] vector memory disabled (no FLOWSPACE_EMBEDDING_URL)")
	}

	// Post-turn effects are registered unconditionally. Each effect runs in
	// its own goroutine with its own timeout and panic guard so one slow or
	// failing observer can never delay or break another (or the turn itself).
	titler := session.NewTitleGenerator(st, cfg.AcpAgentURL, sessions.Broadcaster(), cfg.AcpIdleTimeout)
	runObserver := func(name string, fn func()) {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[flowspace] %s observer panic: %v", name, r)
				}
			}()
			fn()
		}()
	}
	sessions.SetTurnFinishedObserver(func(workspaceID, sessionID string, info session.TurnFinishInfo) {
		runObserver("vector-memory", func() {
			idxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_ = mem.IndexSession(idxCtx, workspaceID, sessionID)
		})
		runObserver("title-generation", func() {
			titler.AfterTurn(workspaceID, sessionID, info)
		})
	})
	log.Print("[flowspace] post-turn observers registered (vector-memory, title-generation)")

	executor := session.NewExecutor(st, sessions, session.ExecutorConfig{
		WorkerPoolSize: cfg.TaskWorkers,
		ScanInterval:   cfg.TaskScanInterval,
	})
	if err := executor.Start(ctx); err != nil {
		log.Fatalf("[flowspace] executor: %v", err)
	}

	// Domain wiring is collected in one facade; the transport layer only sees
	// the generated ServerInterface plus a health probe.
	svc := service.New(st, files, sessions, executor, mem)
	handler := server.New(svc, cfg.MaxUploadBytes).WithSSEHeartbeat(cfg.SSEHeartbeat)

	healthz := func(c *gin.Context) {
		if err := st.Ping(c.Request.Context()); err != nil {
			api.LogInternalError(err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "version": version.Version})
	}

	router, err := api.NewRouter(handler, healthz, api.Options{
		BasePath:           cfg.BasePath,
		Owner:              cfg.Owner,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
	})
	if err != nil {
		log.Fatalf("[flowspace] router: %v", err)
	}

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
