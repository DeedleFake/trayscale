package tsutil

// Explores every sequence of notifies, engine updates, SetRunning calls
// and results, and a dropped connection up to the bound against the
// real Bus.Run, watch, watchOnce, publish, and SetRunning. A fake
// LocalAPI on the test socket from TestMain streams the notifies the
// harness picks, and Bus.setRunning blocks until the harness picks a
// result. After each step the harness waits until Run is blocked in its
// select and the watcher is blocked reading the stream, or the stream
// has dropped. Run by .agents/skills/verify-bus/scripts/check-bus.

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/ipn"
)

type fvBusWorld struct {
	props  *fvProps
	cancel context.CancelFunc
	exited chan struct{}
	b      *Bus
	notes  chan ipn.Notify
	drop   chan struct{}
	cur    *busSignal

	mu      sync.Mutex
	news    []*IPNStatus
	engines int

	run     chan error // the result for the SetRunning in flight
	runDone chan error

	// Ghosts.
	state     ipn.State // what tailscaled last said
	said      bool      // tailscaled said anything since connecting
	dropped   bool
	holding   bool
	heldNew   bool // a status arrived during the hold
	newsAtRun int  // len(news) when the hold started
}

var fvBusStates = []ipn.State{ipn.Stopped, ipn.Starting, ipn.Running, ipn.NeedsLogin}

func fvBusOps() []string {
	var ops []string
	for _, s := range fvBusStates {
		ops = append(ops, "tailscaled notifies "+s.String())
	}
	return append(ops,
		"tailscaled sends an engine update",
		"SetRunning starts",
		"SetRunning succeeds",
		"SetRunning fails",
		"tailscaled drops the connection",
	)
}

var fvBusSrv struct {
	sync.Mutex
	w *fvBusWorld
}

func fvBusServe(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/localapi/v0/watch-ipn-bus" {
		http.NotFound(w, r)
		return
	}
	fvBusSrv.Lock()
	world := fvBusSrv.w
	fvBusSrv.Unlock()
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-world.drop:
			return
		case n := <-world.notes:
			json.MarshalWrite(w, n)
			w.(http.Flusher).Flush()
		}
	}
}

func fvNewBusWorld(props *fvProps) *fvBusWorld {
	ctx, cancel := context.WithCancel(context.Background())
	w := &fvBusWorld{props: props, cancel: cancel, exited: make(chan struct{}), notes: make(chan ipn.Notify), drop: make(chan struct{})}
	fvBusSrv.Lock()
	fvBusSrv.w = w
	fvBusSrv.Unlock()
	w.b = &Bus{
		New: func(s *IPNStatus) {
			w.mu.Lock()
			w.news = append(w.news, s)
			w.mu.Unlock()
		},
		NewEngine: func(*EngineStatus) {
			w.mu.Lock()
			w.engines++
			w.mu.Unlock()
		},
		setRunning: func(ctx context.Context, up bool) error {
			return <-w.run
		},
	}
	w.b.init()
	w.cur = w.b.signals()
	go func() {
		defer close(w.exited)
		w.b.Run(ctx)
	}()
	w.settle(nil)
	return w
}

func (w *fvBusWorld) done() {
	if w.run != nil {
		w.run <- nil
		<-w.runDone
	}
	w.cancel()
	<-w.exited
}

// fvBusIdle reports whether Run is blocked in its select and the watcher
// is blocked reading the stream or waiting to reconnect.
func fvBusIdle() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	run, watch := false, false
	for _, g := range bytes.Split(buf, []byte("\n\n")) {
		if bytes.Contains(g, []byte("tsutil.(*Bus).Run(")) && bytes.Contains(g, []byte("[select")) && !bytes.Contains(g, []byte("(*Bus).publish(")) {
			run = true
		}
		if bytes.Contains(g, []byte("tsutil.(*Bus).watch(")) &&
			(bytes.Contains(g, []byte("(*IPNBusWatcher).Next(")) && (bytes.Contains(g, []byte("[IO wait")) || bytes.Contains(g, []byte("[select"))) ||
				!bytes.Contains(g, []byte("watchOnce(")) && bytes.Contains(g, []byte("[select"))) {
			watch = true
		}
	}
	return run && watch
}

func (w *fvBusWorld) settle(seq []string) {
	idle := 0
	deadline := time.Now().Add(5 * time.Second)
	for idle < 5 {
		if time.Now().After(deadline) {
			panic("Bus did not settle within 5s:\n" + strings.Join(seq, "\n"))
		}
		if fvBusIdle() {
			idle++
		} else {
			idle = 0
		}
		time.Sleep(time.Millisecond)
	}
}

// signalled takes the signals fired since the last call.
func (w *fvBusWorld) signalled() change {
	var c change
	for {
		select {
		case <-w.cur.done:
			c |= w.cur.c
			w.cur = w.cur.next
			continue
		default:
		}
		return c
	}
}

func (w *fvBusWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	w.mu.Lock()
	news, engines := len(w.news), w.engines
	w.mu.Unlock()
	w.signalled()

	switch {
	case strings.HasPrefix(op, "tailscaled notifies "):
		if w.dropped {
			return
		}
		var st ipn.State
		for _, s := range fvBusStates {
			if op == "tailscaled notifies "+s.String() {
				st = s
			}
		}
		changed := !w.said || st != w.state
		w.notes <- ipn.Notify{State: &st}
		w.settle(seq)
		w.said, w.state = true, st
		if w.holding {
			w.heldNew = w.heldNew || changed
		}
		sig := w.signalled()
		w.mu.Lock()
		got := w.news[news:]
		w.mu.Unlock()
		p.check("SignalsNotHeld", !changed || sig&changeState != 0,
			"tailscaled went to %v and no changeState signal fired (holding = %v)\n%v", st, w.holding, trace)
		if w.holding {
			p.check("HoldDefersPublish", len(got) == 0, "New got %d statuses during a SetRunning hold\n%v", len(got), trace)
		} else if changed {
			p.check("PublishesLatest", len(got) == 1 && got[0].State == st && w.b.latest.Load() == got[0] && sig&changePublished != 0,
				"tailscaled went to %v; New got %d statuses, and latest is %v\n%v", st, len(got), fvBusStateOf(w.b.latest.Load()), trace)
		}
	case op == "tailscaled sends an engine update":
		if w.dropped || !w.said {
			return
		}
		w.notes <- ipn.Notify{Engine: &ipn.EngineStatus{}}
		w.settle(seq)
		w.mu.Lock()
		got := w.engines - engines
		w.mu.Unlock()
		p.check("EngineNotHeld", got == 1, "an engine update reached NewEngine %d times (holding = %v)\n%v", got, w.holding, trace)
	case op == "SetRunning starts":
		if w.run != nil {
			return
		}
		w.run, w.runDone = make(chan error), make(chan error, 1)
		go func() { w.runDone <- w.b.SetRunning(context.Background(), true) }()
		// SetRunning holds before it calls setRunning.
		for !fvRunHeld() {
			time.Sleep(time.Millisecond)
		}
		w.settle(seq)
		w.holding, w.heldNew, w.newsAtRun = true, false, news
	case op == "SetRunning succeeds", op == "SetRunning fails":
		if w.run == nil {
			return
		}
		var err error
		if op == "SetRunning fails" {
			err = errors.New("fv: up failed")
		}
		w.run <- err
		<-w.runDone
		w.run = nil
		w.settle(seq)
		w.holding = false
		w.mu.Lock()
		got := w.news[news:]
		w.mu.Unlock()
		latest := w.b.latest.Load()
		switch {
		case w.heldNew:
			p.check("ReleasePublishesPending", len(got) >= 1 && got[0].State == w.state && latest == got[0],
				"the hold ended with tailscaled at %v, and New got %d statuses after it\n%v", w.state, len(got), trace)
		case err != nil && latest != nil:
			p.check("FailureResends", len(got) == 1 && got[0] == latest,
				"SetRunning failed with nothing pending, and New got %d statuses after it, not the latest again\n%v", len(got), trace)
		default:
			p.check("ReleasePublishesPending", len(got) == 0, "the hold ended with nothing new, and New got %d statuses\n%v", len(got), trace)
		}
	case op == "tailscaled drops the connection":
		if w.dropped {
			return
		}
		close(w.drop)
		w.dropped = true
		w.settle(seq)
		latest := w.b.latest.Load()
		w.mu.Lock()
		got := w.news[news:]
		w.mu.Unlock()
		if !w.holding {
			p.check("DropPublishesNoState", latest != nil && latest.State == ipn.NoState && !latest.Prefs.WantRunning() && len(got) == 1,
				"after the connection dropped, latest is %v, and New got %d statuses\n%v", fvBusStateOf(latest), len(got), trace)
		}
		w.state, w.said = ipn.NoState, true
		if w.holding {
			w.heldNew = true
		}
	}
}

func fvRunHeld() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	// The setRunning seam, which runs after Run took the hold.
	return bytes.Contains(buf, []byte("tsutil.fvNewBusWorld.func3("))
}

func fvBusStateOf(s *IPNStatus) string {
	if s == nil {
		return "nil"
	}
	return s.State.String()
}

func (w *fvBusWorld) fingerprint() string {
	return fmt.Sprintf("state=%v said=%v dropped=%v holding=%v heldNew=%v latest=%v", w.state, w.said, w.dropped, w.holding, w.heldNew, fvBusStateOf(w.b.latest.Load()))
}

func TestFVBus(t *testing.T) {
	depth := 6
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	l := listenLocalAPI(t)
	srv := &http.Server{Handler: http.HandlerFunc(fvBusServe)}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })

	props := fvNewProps(t, []string{"PublishesLatest", "SignalsNotHeld", "HoldDefersPublish", "ReleasePublishesPending", "FailureResends", "EngineNotHeld", "DropPublishesNoState"})
	fvExplore(t, depth, fvBusOps(),
		func() *fvBusWorld { return fvNewBusWorld(props) },
		func(w *fvBusWorld, op string, seq []string) { w.step(op, seq) },
		(*fvBusWorld).fingerprint, (*fvBusWorld).done)
	props.report()
}
