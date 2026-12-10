package ui

// Explores every sequence of statuses and fallback timer firings up to
// the bound against the real switchHold, the way App.update drives it:
// a status goes through offer, a hold's start arms a timer that captures
// its generation, and a timer firing calls expire with that generation.
// Run by .agents/skills/verify-switch-hold/scripts/check-switch-hold.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
)

var fvHoldStates = []ipn.State{ipn.NoState, ipn.Starting, ipn.Running, ipn.Stopped, ipn.NeedsLogin}

type fvHoldTimer struct {
	gen   int
	hold  int // which hold armed it, counted from 1
	fired bool
}

type fvHoldWorld struct {
	h      switchHold
	props  *fvProps
	timers []fvHoldTimer
	// Ghosts: the hold in progress (0 for none), how many holds have
	// started, and the latest status offered during the current hold.
	hold   int
	holds  int
	latest *tsutil.IPNStatus
}

func fvHoldOps() []string {
	var ops []string
	for _, online := range []bool{true, false} {
		for _, st := range fvHoldStates {
			for _, want := range []bool{true, false} {
				ops = append(ops, fmt.Sprintf("offer(online=%v, %v, WantRunning=%v)", online, st, want))
			}
		}
	}
	for i := range 3 {
		ops = append(ops, fmt.Sprintf("timer %d fires", i))
	}
	return ops
}

func (w *fvHoldWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	if strings.HasPrefix(op, "timer ") {
		i, _ := strconv.Atoi(strings.Fields(op)[1])
		if i >= len(w.timers) || w.timers[i].fired {
			return
		}
		t := &w.timers[i]
		t.fired = true
		wasActive := w.h.active()
		got := w.h.expire(t.gen)
		if t.hold != w.hold {
			p.check("StaleTimerIgnored", got == nil && w.h.active() == wasActive,
				"a timer armed by hold %d fired during hold %d: expire returned %v and active went %v -> %v\n%v",
				t.hold, w.hold, got != nil, wasActive, w.h.active(), trace)
			return
		}
		p.check("ExpireShowsLatest", got == w.latest && !w.h.active(),
			"the current hold's timer fired: expire returned the latest held status = %v, active after = %v\n%v",
			got == w.latest, w.h.active(), trace)
		w.hold, w.latest = 0, nil
		p.check("ActiveMatchesHold", w.h.active() == (w.hold != 0), "active() = %v after the hold expired\n%v", w.h.active(), trace)
		return
	}

	var online, want bool
	var st string
	fmt.Sscanf(strings.NewReplacer("(", " ", ")", " ", ",", " ", "=", " ").Replace(op), "offer online %t %s WantRunning %t", &online, &st, &want)
	var state ipn.State
	for _, s := range fvHoldStates {
		if s.String() == st {
			state = s
		}
	}
	s := &tsutil.IPNStatus{State: state, Prefs: (&ipn.Prefs{WantRunning: want}).View()}
	wasActive := w.h.active()
	hold, start, gen := w.h.offer(online, s)

	wantHold := online && (state == ipn.NoState || state == ipn.Starting) && want
	p.check("HoldOnlySwitching", hold == wantHold,
		"offer(online=%v, %v, WantRunning=%v) held = %v, want %v\n%v", online, state, want, hold, wantHold, trace)
	p.check("StartOncePerHold", start == (hold && !wasActive),
		"offer returned start = %v with a hold already active = %v and hold = %v\n%v", start, wasActive, hold, trace)

	if hold {
		if start {
			w.holds++
			w.hold = w.holds
			// App.update arms the fallback only when a hold starts.
			if len(w.timers) < 3 {
				w.timers = append(w.timers, fvHoldTimer{gen: gen, hold: w.hold})
			}
		}
		w.latest = s
	} else {
		w.hold, w.latest = 0, nil
	}
	p.check("ActiveMatchesHold", w.h.active() == (w.hold != 0),
		"active() = %v, but the statuses so far leave a hold in progress = %v\n%v", w.h.active(), w.hold != 0, trace)
}

func (w *fvHoldWorld) fingerprint() string {
	var b strings.Builder
	fmt.Fprintf(&b, "active=%v cur=%v", w.h.active(), w.hold != 0)
	if w.latest != nil {
		fmt.Fprintf(&b, " latest=%v", w.latest.State)
	}
	for _, t := range w.timers {
		fmt.Fprintf(&b, " [mine=%v cur=%v fired=%v]", t.gen == w.h.gen, t.hold == w.hold, t.fired)
	}
	return b.String()
}

func TestFVSwitchHold(t *testing.T) {
	depth := 6
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	props := fvNewProps(t, []string{"HoldOnlySwitching", "StartOncePerHold", "ActiveMatchesHold", "StaleTimerIgnored", "ExpireShowsLatest"})
	fvExplore(t, depth, fvHoldOps(),
		func() *fvHoldWorld { return &fvHoldWorld{props: props} },
		func(w *fvHoldWorld, op string, seq []string) { w.step(op, seq) },
		(*fvHoldWorld).fingerprint, nil)
	props.report()
}
