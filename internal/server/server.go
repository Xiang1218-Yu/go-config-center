// Package server is the composition root: it wires the storage, disk
// persistence, manager, notify hub, auth, audit and API layers into a running
// HTTP server. main.go calls New + Start; the server owns graceful shutdown.
package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"config-center/config"
	"config-center/internal/api"
	"config-center/internal/auth"
	"config-center/internal/manager"
	"config-center/internal/notify"
	"config-center/internal/storage"
	"config-center/internal/utils"
)

// Server is the running config-center. It holds its collaborators and the
// *http.Server so it can be shut down cleanly.
type Server struct {
	cfg    config.Config
	store  storage.Store
	disk   *storage.DiskStore
	mgr    *manager.Manager
	hub    *notify.Hub
	tokens *auth.TokenManager
	audit  *auth.Audit
	hand   *api.Handlers
	httpd  *http.Server

	startedAt time.Time
	qps       atomic.Uint64 // request counter for derived QPS
}

// New constructs the server from a resolved config: builds all layers, restores
// state from disk, and ensures a bootstrap admin token exists.
func New(cfg config.Config) (*Server, error) {
	store := storage.NewMemory()
	diskInterval := time.Duration(cfg.PersistInterval) * time.Second
	disk, err := storage.NewDisk(store, cfg.DataDir, diskInterval)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	stateLoaded := true
	if err := disk.Load(ctx); err != nil {
		stateLoaded = false
		log.Printf("warning: failed to load state: %v (starting empty)", err)
		_ = store.Restore(ctx, &storage.Snapshot{})
	}
	if !stateLoaded {
		log.Printf("state recovery continued with empty in-memory data")
	}

	validator := manager.NewValidator()
	hub := notify.NewHub()
	mgr := manager.New(store, validator, hub)
	tokens := auth.NewTokenManager(store)
	audit := auth.NewAudit(10000)

	// Ensure a bootstrap admin token so the operator can mint scoped tokens.
	// The token value is printed once at startup; set CC_DEFAULT_TOKEN to
	// choose it.
	adm, created, err := tokens.EnsureBootstrapAdmin(ctx, cfg.DefaultToken)
	if err != nil {
		return nil, err
	}
	if created {
		log.Printf("bootstrap admin token created: %s", adm.Token)
	} else if cfg.DefaultToken == "" {
		// Don't print existing tokens on restart, but note auth is active.
		log.Printf("using existing admin token (id=%s)", auth.MaskToken(adm.Token))
	}

	srv := &Server{
		cfg:       cfg,
		store:     store,
		disk:      disk,
		mgr:       mgr,
		hub:       hub,
		tokens:    tokens,
		audit:     audit,
		startedAt: utils.Now(),
	}

	hand := api.NewHandlers(api.Deps{
		Manager:  mgr,
		Hub:      hub,
		Tokens:   tokens,
		Audit:    audit,
		Disk:     disk,
		Metrics:  metricsAdapter{srv},
		Saver:    disk,
		LongPoll: time.Duration(cfg.LongPollTimeout) * time.Second,
		Logger:   log.New(os.Stderr, "[api] ", log.LstdFlags),
		AuthOn:   cfg.EnableAuth,
	})
	srv.hand = hand

	srv.httpd = &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      srv.instrument(hand.Router()),
		ReadTimeout:  time.Duration(cfg.ReadTimeout) * time.Second,
		WriteTimeout: time.Duration(cfg.WriteTimeout) * time.Second,
	}
	return srv, nil
}

// instrument wraps the router to count requests for the QPS metric. The router
// already carries its own recovery/logging; this counter runs outside them so
// even rejected/panicked requests are counted.
func (s *Server) instrument(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.qps.Add(1)
		h.ServeHTTP(w, r)
	})
}

// Start launches the background disk saver and the HTTP listener. It blocks
// until SIGINT/SIGTERM arrives, then performs a graceful shutdown that flushes
// the final disk snapshot.
func (s *Server) Start(ctx context.Context) error {
	s.disk.Start(ctx)
	go func() {
		log.Printf("config-center listening on :%s (data=%s)", s.cfg.Port, s.cfg.DataDir)
		if err := s.httpd.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-stop:
	case <-ctx.Done():
	}
	return s.Shutdown(ctx)
}

// Shutdown stops the HTTP listener and the disk saver, flushing a final
// snapshot. It gives in-flight requests up to 10s to finish.
func (s *Server) Shutdown(ctx context.Context) error {
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.httpd.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
	s.hub.CloseAll()
	if err := s.disk.Close(shutdownCtx); err != nil {
		log.Printf("disk close: %v", err)
	}
	log.Printf("config-center stopped")
	return nil
}

// metricsAdapter adapts the Server to the api.metricsSupplier interface.
type metricsAdapter struct{ srv *Server }

func (m metricsAdapter) Stats(ctx context.Context) storage.Stats { return m.srv.store.Stats(ctx) }
func (m metricsAdapter) Subscribers() int                        { return m.srv.hub.Count() }
func (m metricsAdapter) Uptime() time.Duration                   { return time.Since(m.srv.startedAt) }

// QPS reports requests-per-second since process start, derived from the
// instrumented request counter and uptime.
func (m metricsAdapter) QPS() float64 {
	uptime := time.Since(m.srv.startedAt).Seconds()
	if uptime <= 0 {
		return 0
	}
	return float64(m.srv.qps.Load()) / uptime
}

// MemBytes reports the Go runtime's in-use heap allocation in bytes.
func (m metricsAdapter) MemBytes() uint64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.Alloc
}
