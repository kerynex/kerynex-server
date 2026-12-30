package infra

import (
	"context"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	"go.uber.org/zap"
)

// BackgroundGroup manages fire-and-forget goroutines with bounded
// concurrency and graceful shutdown. Every submitted task gets a
// timeout context so a single slow publish cannot leak a goroutine.
type BackgroundGroup struct {
	sem     chan struct{}
	timeout time.Duration
	done    chan struct{}
}

// NewBackgroundGroup creates a group that allows at most maxWorkers
// concurrent background tasks. Each task is given taskTimeout to
// complete before its context is cancelled.
func NewBackgroundGroup(maxWorkers int, taskTimeout time.Duration) *BackgroundGroup {
	return &BackgroundGroup{
		sem:     make(chan struct{}, maxWorkers),
		timeout: taskTimeout,
		done:    make(chan struct{}),
	}
}

// Go submits fn for background execution. If the group is shut down
// or the semaphore is full, the task is dropped with a warning log.
// fn receives a context derived from context.Background() (detached
// from the caller) with the configured timeout.
func (g *BackgroundGroup) Go(fn func(ctx context.Context)) {
	select {
	case <-g.done:
		kxlog.Warn("background group shut down, dropping task")
		return
	default:
	}

	select {
	case g.sem <- struct{}{}:
	default:
		kxlog.Warn("background group at capacity, dropping task")
		return
	}

	go func() {
		defer func() { <-g.sem }()
		ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
		defer cancel()
		fn(ctx)
	}()
}

// Shutdown signals the group to stop accepting new tasks and waits
// for all in-flight tasks to finish (bounded by their individual
// timeouts). Call once during process shutdown.
func (g *BackgroundGroup) Shutdown() {
	close(g.done)
	// Drain the semaphore to wait for in-flight goroutines.
	for range cap(g.sem) {
		g.sem <- struct{}{}
	}
	kxlog.Info("background group shut down", zap.Int("capacity", cap(g.sem)))
}
