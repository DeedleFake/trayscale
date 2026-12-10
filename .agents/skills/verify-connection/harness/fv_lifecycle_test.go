package ui

// Explores every sequence of statuses, background work, and the window
// opening and closing up to the bound against the real App: update and
// showIPN for each status, spin and stopSpin around each piece of work
// as saveFile and pushFile do, onAppActivate to open the window, and
// the window's close-request handler to close it. After each step the
// harness runs the main loop until it is idle. Run by
// .agents/skills/verify-connection/scripts/check-connection.

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/glib"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
)

type fvLifeWorld struct {
	props *fvProps
	a     *App

	// Ghosts.
	last       *tsutil.IPNStatus
	work       int  // spin calls not yet matched by stopSpin
	seenOnline bool // a status was online
	// openedBusy: the window opened with work in flight, and no spin or
	// stopSpin has run since to set the spinner.
	openedBusy bool
}

var fvLifeOps = []string{
	"tailscaled reports Running",
	"tailscaled reports Running for a user who isn't the operator",
	"tailscaled reports Stopped",
	"tailscaled reports NeedsLogin",
	"tailscaled reports NoState",
	"a save or send starts",
	"a save or send finishes",
	"an engine update arrives",
	"a waiting-files list arrives",
	"the window opens",
	"the window closes",
}

var (
	fvLifeOperator string
	t0ctx          context.Context
)

func fvLifeStatus(state ipn.State, operator string) *tsutil.IPNStatus {
	return &tsutil.IPNStatus{State: state, Prefs: (&ipn.Prefs{WantRunning: state == ipn.Running, OperatorUser: operator}).View()}
}

func fvPump() {
	ctx := glib.MainContextDefault()
	idle := 0
	deadline := time.Now().Add(500 * time.Millisecond)
	for idle < 3 && time.Now().Before(deadline) {
		if ctx.Iteration(false) {
			idle = 0
			continue
		}
		idle++
		time.Sleep(time.Millisecond)
	}
}

func (w *fvLifeWorld) step(op string, seq []string) {
	p, a := w.props, w.a
	trace := strings.Join(seq, "\n")
	var status *tsutil.IPNStatus
	switch op {
	case "tailscaled reports Running":
		status = fvLifeStatus(ipn.Running, fvLifeOperator)
	case "tailscaled reports Running for a user who isn't the operator":
		status = fvLifeStatus(ipn.Running, "")
	case "tailscaled reports Stopped":
		status = fvLifeStatus(ipn.Stopped, fvLifeOperator)
	case "tailscaled reports NeedsLogin":
		status = fvLifeStatus(ipn.NeedsLogin, fvLifeOperator)
	case "tailscaled reports NoState":
		// As the bus reports a dropped connection, so no hold.
		status = fvLifeStatus(ipn.NoState, fvLifeOperator)
	case "a save or send starts":
		a.spin()
		w.work++
		w.openedBusy = false
	case "a save or send finishes":
		if w.work == 0 {
			return
		}
		a.stopSpin()
		w.work--
		w.openedBusy = false
	case "an engine update arrives":
		a.update(&tsutil.EngineStatus{})
	case "a waiting-files list arrives":
		a.update(&tsutil.FileStatus{Profile: "p"})
	case "the window opens":
		if a.win != nil {
			return
		}
		a.onAppActivate(t0ctx)
		w.openedBusy = w.work > 0
	case "the window closes":
		if a.win == nil {
			return
		}
		a.win.MainWindow.Close()
	}
	if status != nil {
		a.update(status)
		w.last = status
		w.seenOnline = w.seenOnline || status.Online()
	}
	fvPump()

	if w.last != nil {
		p.check("OnlineMatchesStatus", a.online == w.last.Online(),
			"a.online = %v after tailscaled reported %v\n%v", a.online, w.last.State, trace)
		if !w.last.Online() {
			p.check("OfflineClearsEngine", a.engine == nil,
				"offline with an engine status left\n%v", trace)
			p.check("OfflineClearsWaiting", a.waiting == nil,
				"offline with a waiting-files list left\n%v", trace)
		}
	}
	p.check("OperatorCheckedOnce", a.operatorCheck == w.seenOnline,
		"operatorCheck = %v, but a status was online = %v\n%v", a.operatorCheck, w.seenOnline, trace)
	p.check("SpinCountsWork", a.spinnum == w.work, "spinnum = %d with %d pieces of work in flight\n%v", a.spinnum, w.work, trace)
	if a.win != nil {
		spinner := "SpinnerShowsWork"
		if w.openedBusy {
			spinner = "SpinnerShownOnOpen"
		}
		p.check(spinner, a.win.WorkSpinner.GetVisible() == (w.work > 0),
			"the work spinner is visible = %v with %d pieces of work in flight\n%v", a.win.WorkSpinner.GetVisible(), w.work, trace)
		if w.last != nil {
			p.check("WindowFollowsStatus", a.win.ipn == w.last,
				"the open window shows a status other than the last one tailscaled reported\n%v", trace)
		}
	}
}

func (w *fvLifeWorld) fingerprint() string {
	var st string
	if w.last != nil {
		st = fmt.Sprint(w.last.State, w.last.Prefs.OperatorUser() == fvLifeOperator)
	}
	return fmt.Sprintf("last=%v work=%d online=%v win=%v busy=%v engine=%v waiting=%v", st, min(w.work, 2), w.seenOnline, w.a.win != nil, w.openedBusy, w.a.engine != nil, w.a.waiting != nil)
}

func (w *fvLifeWorld) done() {
	for w.work > 0 {
		w.a.stopSpin()
		w.work--
	}
	if w.a.win != nil {
		w.a.win.MainWindow.Close()
	}
	fvPump()
}

var fvLifeID int

func TestFVAppLifecycle(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 5
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	fvLifeOperator = u.Username
	t0ctx = t.Context()

	props := fvNewProps(t, []string{"OnlineMatchesStatus", "OfflineClearsEngine", "OfflineClearsWaiting", "OperatorCheckedOnce", "SpinCountsWork", "SpinnerShowsWork", "SpinnerShownOnOpen", "WindowFollowsStatus"}, fvLifeKnown...)
	fvExplore(t, depth, fvLifeOps,
		func() *fvLifeWorld {
			fvLifeID++
			a := &App{app: newTestApp(t, "fv-life-"+strconv.Itoa(fvLifeID)), files: new(tsutil.Files), profiles: new(tsutil.Profiles)}
			return &fvLifeWorld{props: props, a: a}
		},
		func(w *fvLifeWorld, op string, seq []string) { w.step(op, seq) },
		(*fvLifeWorld).fingerprint, (*fvLifeWorld).done)
	props.report()
}

// fvLifeKnown are the findings in SKILL.md.
var fvLifeKnown = []string{"OfflineClearsWaiting", "SpinnerShownOnOpen"}
