// Package jobs runs queued episodes one at a time, so video encoding and
// speech synthesis never compete for the CPU. The store is the queue: work
// survives restarts and adding an episode never blocks on a full channel.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

const defaultTimeout = 2 * time.Hour

// Progress counts finished steps of a running job, such as narrated chunks.
type Progress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type Report func(Progress)

// Processor produces one kind of episode. Run must mark the episode ready
// itself; the worker marks it failed when Run returns an error.
type Processor struct {
	Run     func(ctx context.Context, ep store.Episode, report Report) error
	Timeout time.Duration
}

type Worker struct {
	store      *store.Store
	logger     *slog.Logger
	processors map[store.Kind]Processor
	wake       chan struct{}

	mu       sync.Mutex
	cancels  map[string]context.CancelFunc
	progress map[string]Progress
}

func New(st *store.Store, logger *slog.Logger, processors map[store.Kind]Processor) *Worker {
	return &Worker{
		store:      st,
		logger:     logger,
		processors: processors,
		wake:       make(chan struct{}, 1),
		cancels:    make(map[string]context.CancelFunc),
		progress:   make(map[string]Progress),
	}
}

func (w *Worker) Start(ctx context.Context) {
	go w.loop(ctx)
}

func (w *Worker) loop(ctx context.Context) {
	for {
		last := ""
		for ctx.Err() == nil {
			ep, ok := w.store.NextQueued()
			// The same episode coming back means it could not leave the queue,
			// for example because the store cannot write; wait for the next wake.
			if !ok || ep.ID == last {
				break
			}
			last = ep.ID
			w.Process(ctx, ep.ID)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		}
	}
}

// Wake tells the worker that new work may be queued.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Cancel stops an in-flight job, for example when its episode is deleted.
func (w *Worker) Cancel(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cancel, ok := w.cancels[id]; ok {
		cancel()
	}
}

func (w *Worker) Progress(id string) (Progress, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.progress[id]
	return p, ok
}

// Process runs one episode to completion. It is synchronous so tests can call
// it directly; Start drains the queue with a single goroutine.
func (w *Worker) Process(ctx context.Context, id string) {
	if ep, ok := w.store.Get(id); !ok || ep.Status == store.StatusReady {
		return
	}
	ep, err := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusWorking
		ep.Error = ""
	})
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			w.logger.Error("mark episode working", "id", id, "error", err)
		}
		return
	}

	processor, ok := w.processors[ep.Kind]
	if !ok {
		w.fail(id, fmt.Errorf("no processor for %q episodes", ep.Kind))
		return
	}
	timeout := processor.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	w.mu.Lock()
	w.cancels[id] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cancels, id)
		delete(w.progress, id)
		w.mu.Unlock()
	}()

	err = processor.Run(ctx, ep, func(p Progress) {
		w.mu.Lock()
		w.progress[id] = p
		w.mu.Unlock()
	})
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("timed out")
	}
	w.fail(id, err)
}

func (w *Worker) fail(id string, err error) {
	w.logger.Error("episode failed", "id", id, "error", err)
	if _, updateErr := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusFailed
		ep.Error = truncate(err.Error(), 800)
	}); updateErr != nil && !errors.Is(updateErr, store.ErrNotFound) {
		w.logger.Error("mark episode failed", "id", id, "error", updateErr)
	}
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
