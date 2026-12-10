package tsutil

// Explores every sequence of bus signals, refreshes, and fetch results
// up to the bound against the real fetchLoop, the loop under
// Profiles.Run. The fetch function blocks until the harness picks its
// result, and the harness waits for the loop to settle after each step:
// either a fetch is running or the loop is blocked in await. Run by
// .agents/skills/verify-profiles/scripts/check-profiles.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fvOutsideMask is a change bit that profilesTriggers doesn't have.
const fvOutsideMask change = 1 << 12

type fvFetchWorld struct {
	props   *fvProps
	prior   int // the most failures in a row before a success, capped
	cancel  context.CancelFunc
	exited  chan struct{}
	bus     *Bus
	refresh chan struct{}
	calls   chan chan error // a running fetch waits for its result here
	running chan error

	// Ghosts: a trigger arrived since the running or last fetch
	// started, the failures in a row so far, and whether the last
	// fetch failed with its retry due at once.
	owed     bool
	failures int
	due      bool
	fetches  int
}

var fvFetchOps = []string{
	"a signal in profilesTriggers fires",
	"a signal outside profilesTriggers fires",
	"Refresh",
	"the fetch succeeds",
	"the fetch fails and its retry is not due yet",
	"the fetch fails and its retry is due",
}

func fvNewFetchWorld(props *fvProps) *fvFetchWorld {
	ctx, cancel := context.WithCancel(context.Background())
	w := &fvFetchWorld{props: props, cancel: cancel, exited: make(chan struct{}), bus: new(Bus), refresh: make(chan struct{}, 1), calls: make(chan chan error)}
	go func() {
		defer close(w.exited)
		fetchLoop(ctx, w.bus, profilesTriggers, w.refresh, "fv fetch", func(ctx context.Context) error {
			res := make(chan error)
			select {
			case w.calls <- res:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-res:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	w.settle(nil)
	return w
}

func (w *fvFetchWorld) done() {
	w.cancel()
	<-w.exited
}

// fvLoopIdle reports whether a goroutine is blocked in await's select.
func fvLoopIdle() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for _, g := range bytes.Split(buf, []byte("\n\n")) {
		if bytes.Contains(g, []byte("[select")) && bytes.Contains(g, []byte("tsutil.await(")) {
			return true
		}
	}
	return false
}

// settle waits until a fetch is running or the loop is blocked in
// await, and checks the properties about which one it is.
func (w *fvFetchWorld) settle(seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	idleSince := time.Time{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case res := <-w.calls:
			cause := w.fetches == 0 || w.owed || w.due
			p.check("NoFetchWithoutCause", cause, "a fetch started with no trigger since the last one and no retry due\n%v", trace)
			p.check("RetriesStop", !w.due || w.owed || w.failures <= maxRetries,
				"a fetch started as retry %d of a fetch that keeps failing, past maxRetries = %d\n%v", w.failures, maxRetries, trace)
			w.fetches++
			w.owed, w.due, w.running = false, false, res
			return
		default:
		}
		if fvLoopIdle() {
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) > 30*time.Millisecond {
				p.check("OneFetchPerBatch", !w.owed, "the loop is waiting with a trigger that arrived during or after the last fetch still unfetched\n%v", trace)
				p.check("RetryNeedsFailure", !w.due || w.failures > maxRetries,
					"the loop is waiting after failure %d in a row, whose retry was due\n%v", w.failures, trace)
				w.due = false
				return
			}
		} else {
			idleSince = time.Time{}
		}
		time.Sleep(2 * time.Millisecond)
	}
	panic("fetchLoop neither fetched nor waited within 5s:\n" + trace)
}

func (w *fvFetchWorld) step(op string, seq []string) {
	switch op {
	case fvFetchOps[0]:
		w.bus.fire(changeState)
		w.owed = true
	case fvFetchOps[1]:
		w.bus.fire(fvOutsideMask)
	case fvFetchOps[2]:
		kick(w.refresh)
		w.owed = true
	default:
		if w.running == nil {
			return
		}
		var err error
		switch op {
		case fvFetchOps[3]:
			// Kept in the fingerprint, so that a loop that forgot to
			// reset its count isn't merged with one that never failed.
			w.prior = min(max(w.prior, w.failures), maxRetries+1)
			w.failures = 0
		case fvFetchOps[4]:
			retryBase = time.Hour
			err = errors.New("fv: fetch failed")
			w.failures++
		case fvFetchOps[5]:
			retryBase = 0
			err = errors.New("fv: fetch failed")
			w.failures++
			w.due = true
		}
		res := w.running
		w.running = nil
		res <- err
	}
	// While a fetch runs, the loop is inside it, so a trigger changes
	// nothing until the fetch returns.
	if w.running == nil {
		w.settle(seq)
	}
}

func (w *fvFetchWorld) fingerprint() string {
	f := w.failures
	if f > maxRetries+1 {
		f = maxRetries + 1
	}
	return fmt.Sprintf("running=%v owed=%v failures=%d prior=%d", w.running != nil, w.owed, f, w.prior)
}

func TestFVFetchLoop(t *testing.T) {
	depth := 9
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	old := retryBase
	t.Cleanup(func() { retryBase = old })
	props := fvNewProps(t, []string{"OneFetchPerBatch", "NoFetchWithoutCause", "RetriesStop", "RetryNeedsFailure"})
	fvExplore(t, depth, fvFetchOps,
		func() *fvFetchWorld { return fvNewFetchWorld(props) },
		func(w *fvFetchWorld, op string, seq []string) { w.step(op, seq) },
		(*fvFetchWorld).fingerprint, (*fvFetchWorld).done)
	props.report()
}
