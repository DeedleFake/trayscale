package tsutil

// Explores every sequence of check results, refreshes, and bus resets up
// to the bound against the real Files.Run. A fake LocalAPI on the test
// socket from TestMain holds each waiting-files request until the
// harness picks its answer, and the harness waits for the poller to
// settle after each step: either a check is waiting for its answer or
// the poller is blocked in filesRun.next with none. The Interval timer
// is an hour, so only retries, refreshes, resets, and empty lists start
// a check. Run by .agents/skills/verify-files-poller/scripts/check-files-poller.

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
)

// fvFilesReq is one waiting-files request the fake LocalAPI holds.
type fvFilesReq struct {
	long   bool // it asked to wait for a file
	answer chan func(http.ResponseWriter)
	gone   <-chan struct{}
}

var (
	fvFilesMu   sync.Mutex
	fvFilesReqs chan *fvFilesReq // the current world's
)

func fvFilesServe(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/localapi/v0/profiles/current":
		json.MarshalWrite(w, ipn.LoginProfile{ID: "pA"})
	case "/localapi/v0/files/":
		fvFilesMu.Lock()
		reqs := fvFilesReqs
		fvFilesMu.Unlock()
		ws := r.FormValue("waitsec")
		req := &fvFilesReq{long: ws != "" && ws != "0", answer: make(chan func(http.ResponseWriter), 1), gone: r.Context().Done()}
		select {
		case reqs <- req:
		case <-r.Context().Done():
			return
		}
		select {
		case f := <-req.answer:
			f(w)
		case <-r.Context().Done():
		}
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

type fvFilesWorld struct {
	props   *fvProps
	cancel  context.CancelFunc
	exited  chan struct{}
	f       *Files
	reqs    chan *fvFilesReq
	pushed  []*FileStatus
	pushMu  sync.Mutex
	running *fvFilesReq

	// Ghosts.
	owed bool // a refresh or reset that no check has answered yet
	// unseen: Files hasn't looked at the bus's state yet. The first
	// check after Run starts ends in drain finding a state other than
	// filesRun.state's zero value, which resets and checks again.
	unseen   bool
	due      bool // the last check failed with its retry due at once
	empty    bool // the last check answered an empty list, so a long poll follows
	failures int
	prior    int // the most failures in a row before they were reset, capped, so that a run that forgot to reset isn't merged with one that never failed
	checks   int
	pushes   int // pushes seen when the last check was answered
	lastNT   bool
}

var fvFilesOps = []string{
	"the check answers no files",
	"the check answers a.txt",
	"the check fails and its retry is not due yet",
	"the check fails and its retry is due",
	"the check fails because Taildrop is off",
	"Refresh",
	"the bus fires changeState",
}

func fvNewFilesWorld(t *testing.T, props *fvProps) *fvFilesWorld {
	ctx, cancel := context.WithCancel(context.Background())
	w := &fvFilesWorld{props: props, cancel: cancel, exited: make(chan struct{}), reqs: make(chan *fvFilesReq)}
	fvFilesMu.Lock()
	fvFilesReqs = w.reqs
	fvFilesMu.Unlock()
	bus := new(Bus)
	bus.init()
	bus.latest.Store(&IPNStatus{State: ipn.Running, Prefs: (&ipn.Prefs{WantRunning: true}).View()})
	w.f = &Files{Bus: bus, Interval: time.Hour, Wait: time.Minute, New: func(s *FileStatus) {
		w.pushMu.Lock()
		w.pushed = append(w.pushed, s)
		w.pushMu.Unlock()
	}}
	go func() {
		defer close(w.exited)
		w.f.Run(ctx)
	}()
	w.owed, w.unseen = true, true // the first check, and the one after its reset
	w.settle(nil)
	return w
}

func (w *fvFilesWorld) done() {
	w.cancel()
	<-w.exited
}

func fvPollerIdle() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for _, g := range bytes.Split(buf, []byte("\n\n")) {
		if bytes.Contains(g, []byte("[select")) && bytes.Contains(g, []byte("tsutil.(*filesRun).next(")) &&
			!bytes.Contains(g, []byte("tsutil.(*filesRun).check(")) {
			return true
		}
	}
	return false
}

func (w *fvFilesWorld) settle(seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	idleSince := time.Time{}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case req := <-w.reqs:
			cause := w.owed || w.due || w.empty || w.unseen
			p.check("CheckOnlyWhenAsked", cause, "a check started with no refresh, reset, due retry, or empty list before it\n%v", trace)
			p.check("BackoffStops", !w.due || w.owed || w.failures <= maxRetries,
				"a check started as retry %d of a check that keeps failing, past maxRetries = %d\n%v", w.failures, maxRetries, trace)
			p.check("NoTaildropWaits", !w.lastNT || w.owed, "a check started after Taildrop was off with no refresh or reset\n%v", trace)
			w.checks++
			w.owed, w.due, w.empty, w.lastNT, w.running = false, false, false, false, req
			return
		default:
		}
		if fvPollerIdle() {
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) > 30*time.Millisecond {
				p.check("CheckOnlyWhenAsked", !w.owed && !w.empty, "the poller is waiting with a refresh, reset, or empty list unanswered\n%v", trace)
				p.check("BackoffStops", !w.due || w.failures > maxRetries,
					"the poller is waiting after failure %d in a row, whose retry was due\n%v", w.failures, trace)
				w.due = false
				return
			}
		} else {
			idleSince = time.Time{}
		}
		time.Sleep(2 * time.Millisecond)
	}
	panic("Files neither checked nor waited within 5s:\n" + trace)
}

func (w *fvFilesWorld) answer(seq []string, f func(http.ResponseWriter)) {
	if w.unseen && w.checks == 1 {
		w.owed = true
	}
	w.unseen = false
	req := w.running
	w.running = nil
	w.pushMu.Lock()
	before := len(w.pushed)
	w.pushMu.Unlock()
	req.answer <- f
	w.settle(seq)
	w.pushMu.Lock()
	w.pushes = len(w.pushed) - before
	w.pushMu.Unlock()
}

func (w *fvFilesWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	fail := func(w2 http.ResponseWriter) { http.Error(w2, "fv: busy", http.StatusInternalServerError) }
	switch op {
	case "Refresh":
		// A long poll answers once a file arrives, so it already
		// answers a refresh.
		if w.running == nil || !w.running.long {
			w.owed = true
		}
		w.f.Refresh()
		if w.running == nil {
			w.settle(seq)
		}
		return
	case "the bus fires changeState":
		w.f.Bus.fire(changeState)
		// The reset forgets the failures too.
		w.owed, w.unseen = true, false
		w.prior, w.failures = min(max(w.prior, w.failures), maxRetries+1), 0
		if w.running != nil {
			// The reset cancels the check.
			<-w.running.gone
			w.running = nil
		}
		w.settle(seq)
		return
	}
	if w.running == nil {
		return
	}
	if w.unseen && w.checks == 1 {
		// drain drops this answer, whatever it is, and checks again.
		w.answer(seq, fail)
		return
	}
	switch op {
	case "the check answers no files":
		w.prior, w.failures = min(max(w.prior, w.failures), maxRetries+1), 0
		// An empty list is followed by a long poll for a file.
		w.empty = true
		w.answer(seq, func(w2 http.ResponseWriter) { w2.Write([]byte("[]")) })
	case "the check answers a.txt":
		w.prior, w.failures = min(max(w.prior, w.failures), maxRetries+1), 0
		w.answer(seq, func(w2 http.ResponseWriter) { w2.Write([]byte(`[{"Name":"a.txt","Size":1}]`)) })
	case "the check fails and its retry is not due yet":
		retryBase = time.Hour
		w.failures++
		w.answer(seq, fail)
		p.check("FailedCheckPushesNothing", w.pushes == 0, "a failed check pushed %d lists\n%v", w.pushes, trace)
	case "the check fails and its retry is due":
		retryBase = 0
		w.failures++
		w.due = true
		w.answer(seq, fail)
		p.check("FailedCheckPushesNothing", w.pushes == 0, "a failed check pushed %d lists\n%v", w.pushes, trace)
	case "the check fails because Taildrop is off":
		w.prior, w.failures = min(max(w.prior, w.failures), maxRetries+1), 0
		w.lastNT = true
		w.answer(seq, func(w2 http.ResponseWriter) { http.Error(w2, taildrop.ErrNoTaildrop.Error(), http.StatusForbidden) })
		w.pushMu.Lock()
		var last *FileStatus
		if len(w.pushed) > 0 {
			last = w.pushed[len(w.pushed)-1]
		}
		w.pushMu.Unlock()
		p.check("NoTaildropWaits", last != nil && len(last.Files) == 0,
			"after Taildrop was off, the last list pushed is %+v, want an empty one\n%v", last, trace)
		if w.running != nil {
			w.lastNT = false
		}
	}
}

func (w *fvFilesWorld) fingerprint() string {
	f := min(w.failures, maxRetries+1)
	w.pushMu.Lock()
	var last []apitype.WaitingFile
	lastProf := ipn.ProfileID("?")
	if len(w.pushed) > 0 {
		last, lastProf = w.pushed[len(w.pushed)-1].Files, w.pushed[len(w.pushed)-1].Profile
	}
	w.pushMu.Unlock()
	long := w.running != nil && w.running.long
	return fmt.Sprintf("running=%v long=%v owed=%v empty=%v nt=%v failures=%d prior=%d last=%v/%v",
		w.running != nil, long, w.owed, w.empty, w.lastNT, f, w.prior, lastProf, slices.Clone(last))
}

func TestFVFilesRun(t *testing.T) {
	depth := 8
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	old := retryBase
	t.Cleanup(func() { retryBase = old })
	l := listenLocalAPI(t)
	srv := &http.Server{Handler: http.HandlerFunc(fvFilesServe)}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	props := fvNewProps(t, []string{"FailedCheckPushesNothing", "BackoffStops", "NoTaildropWaits", "CheckOnlyWhenAsked"})
	fvExplore(t, depth, fvFilesOps,
		func() *fvFilesWorld { return fvNewFilesWorld(t, props) },
		func(w *fvFilesWorld, op string, seq []string) { w.step(op, seq) },
		(*fvFilesWorld).fingerprint, (*fvFilesWorld).done)
	props.report()
}
