package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

func newStore(t *testing.T, episodes ...store.Episode) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range episodes {
		if err := st.Add(ep); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestProcessDispatchesByKindAndMarksFailure(t *testing.T) {
	st := newStore(t,
		store.Episode{ID: "v", Kind: store.KindVideo, Status: store.StatusQueued},
		store.Episode{ID: "a", Kind: store.KindArticle, Status: store.StatusQueued},
	)
	var ran []string
	w := New(st, quietLogger(), map[store.Kind]Processor{
		store.KindVideo: {Run: func(_ context.Context, ep store.Episode, _ Report) error {
			ran = append(ran, "video:"+ep.ID)
			_, err := st.Update(ep.ID, func(ep *store.Episode) { ep.Status = store.StatusReady })
			return err
		}},
		store.KindArticle: {Run: func(_ context.Context, ep store.Episode, _ Report) error {
			ran = append(ran, "article:"+ep.ID)
			return errors.New("engine offline")
		}},
	})

	w.Process(context.Background(), "v")
	w.Process(context.Background(), "a")

	if len(ran) != 2 || ran[0] != "video:v" || ran[1] != "article:a" {
		t.Fatalf("ran = %v", ran)
	}
	if ep, _ := st.Get("v"); ep.Status != store.StatusReady {
		t.Fatalf("video status = %q", ep.Status)
	}
	ep, _ := st.Get("a")
	if ep.Status != store.StatusFailed || ep.Error != "engine offline" {
		t.Fatalf("article = %q %q", ep.Status, ep.Error)
	}
}

func TestProcessFailsUnknownKind(t *testing.T) {
	st := newStore(t, store.Episode{ID: "x", Kind: "podcast", Status: store.StatusQueued})
	New(st, quietLogger(), nil).Process(context.Background(), "x")
	if ep, _ := st.Get("x"); ep.Status != store.StatusFailed {
		t.Fatalf("status = %q", ep.Status)
	}
}

func TestProcessReportsTimeout(t *testing.T) {
	st := newStore(t, store.Episode{ID: "slow", Status: store.StatusQueued})
	w := New(st, quietLogger(), map[store.Kind]Processor{
		store.KindVideo: {Timeout: time.Millisecond, Run: func(ctx context.Context, _ store.Episode, _ Report) error {
			<-ctx.Done()
			return ctx.Err()
		}},
	})
	w.Process(context.Background(), "slow")
	if ep, _ := st.Get("slow"); ep.Status != store.StatusFailed || ep.Error != "timed out" {
		t.Fatalf("episode = %q %q", ep.Status, ep.Error)
	}
}

func TestProgressIsVisibleOnlyWhileRunning(t *testing.T) {
	st := newStore(t, store.Episode{ID: "a", Kind: store.KindArticle, Status: store.StatusQueued})
	var w *Worker
	var seen Progress
	w = New(st, quietLogger(), map[store.Kind]Processor{
		store.KindArticle: {Run: func(_ context.Context, ep store.Episode, report Report) error {
			report(Progress{Done: 3, Total: 8})
			seen, _ = w.Progress(ep.ID)
			_, err := st.Update(ep.ID, func(ep *store.Episode) { ep.Status = store.StatusReady })
			return err
		}},
	})
	w.Process(context.Background(), "a")
	if seen != (Progress{Done: 3, Total: 8}) {
		t.Fatalf("progress during run = %+v", seen)
	}
	if _, ok := w.Progress("a"); ok {
		t.Fatal("progress outlived the job")
	}
}

func TestStartDrainsQueueOldestFirstAndWakes(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	st := newStore(t,
		store.Episode{ID: "second", Status: store.StatusQueued, Published: base.Add(time.Minute)},
		store.Episode{ID: "first", Status: store.StatusQueued, Published: base},
	)
	var mu sync.Mutex
	var order []string
	done := make(chan struct{}, 8)
	w := New(st, quietLogger(), map[store.Kind]Processor{
		store.KindVideo: {Run: func(_ context.Context, ep store.Episode, _ Report) error {
			mu.Lock()
			order = append(order, ep.ID)
			mu.Unlock()
			_, err := st.Update(ep.ID, func(ep *store.Episode) { ep.Status = store.StatusReady })
			done <- struct{}{}
			return err
		}},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	waitFor(t, done)
	waitFor(t, done)

	if err := st.Add(store.Episode{ID: "third", Status: store.StatusQueued, Published: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		w.Wake() // never blocks, however often it is called
	}
	waitFor(t, done)

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 3 || order[0] != "first" || order[1] != "second" || order[2] != "third" {
		t.Fatalf("order = %v", order)
	}
}

func TestCancelStopsRunningJobWithoutFailingIt(t *testing.T) {
	st := newStore(t, store.Episode{ID: "e", Status: store.StatusQueued})
	started := make(chan struct{})
	var w *Worker
	w = New(st, quietLogger(), map[store.Kind]Processor{
		store.KindVideo: {Run: func(ctx context.Context, ep store.Episode, _ Report) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}},
	})
	finished := make(chan struct{})
	go func() { w.Process(context.Background(), "e"); close(finished) }()
	<-started
	w.Cancel("e")
	<-finished
	if ep, _ := st.Get("e"); ep.Status == store.StatusFailed {
		t.Fatalf("cancelled job was marked failed: %q", ep.Error)
	}
}

func waitFor(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for job")
	}
}
