package infra

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
)

// HealthHandler returns an HTTP handler that responds 200 OK to
// GET /healthz. Used by Kubernetes liveness/readiness probes.
func HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

// StartHealthServer starts a lightweight HTTP server for health checks
// on the given listen config. Returns a shutdown function. Used by
// processes that don't have their own HTTP server (Sync, Worker).
func StartHealthServer(cfg kxconfig.ListenConfig) (*http.Server, error) {
	if cfg.Port == 0 {
		return nil, nil
	}
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           HealthHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		kxlog.Info("health server listening", zap.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			kxlog.Error("health server failed", zap.Error(err))
		}
	}()
	return srv, nil
}
