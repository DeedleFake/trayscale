package ui

// Explores every sequence of peer search input and the window opening
// and closing up to the bound against the real App and MainWindow: the
// search button, the search bar closing as Escape closes it, typing in
// the search entry, the peer search action, ShowPage on a peer the
// search hides, and the window's close-request handler. After each step
// the harness runs the main loop until it is idle, waiting for the
// search entry's delayed search-changed after a text change. Run by
// .agents/skills/verify-sidebar/scripts/check-sidebar.

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/tailcfg"
)

type fvSearchWorld struct {
	props  *fvProps
	a      *App
	status *tsutil.IPNStatus
	// Ghost: the page ShowPage was last asked for in this window, if it
	// returned true.
	shown  string
	showOK bool
	// searchChanged counts the search entry's search-changed signals,
	// counted by a handler that runs after MainWindow's own.
	searchChanged int
	hooked        *MainWindow
}

// hookSearch counts search-changed on win's entry. A new window has a
// new entry, so it hooks once per window.
func (w *fvSearchWorld) hookSearch(win *MainWindow) {
	if w.hooked != win {
		w.hooked = win
		gutil.Connect(win.PeerSearchEntry, win.PeerSearchEntry.ConnectSearchChanged, func(gtk.SearchEntry) {
			w.searchChanged++
		})
	}
}

var fvSearchOps = []string{
	"the user clicks the search button",
	"the user presses Escape",
	"the user types alpha",
	"the user types a space",
	"the user clears the search entry",
	"the peer search action runs",
	"the app shows bravo's page",
	"the window closes",
	"the window opens",
}

// fvSearchPump runs the main loop until it is idle and at least wait has
// passed, so that GtkSearchEntry's delayed search-changed has fired.
func fvSearchPump(wait time.Duration) {
	ctx := glib.MainContextDefault()
	start := time.Now()
	idle := 0
	for (idle < 3 || time.Since(start) < wait) && time.Since(start) < 5*time.Second {
		if ctx.Iteration(false) {
			idle = 0
			continue
		}
		idle++
		time.Sleep(time.Millisecond)
	}
}

func fvSearchStatus() *tsutil.IPNStatus {
	n := &mirrorTailnet{
		peers: []mirrorPeer{{present: true, online: true, name: 0}, {present: true, online: true, name: 1}, {present: true, online: false, name: 3}},
		views: make([]tailcfg.NodeView, 3),
		exit:  -1,
	}
	return n.status()
}

// bravo is mirrorTailnet's peer 1.
const fvSearchBravo = "p1"

func (w *fvSearchWorld) step(op string, seq []string) {
	p, a := w.props, w.a
	trace := strings.Join(seq, "\n")
	wait := time.Duration(0)
	win := a.win
	if win == nil && op != "the window opens" {
		return
	}
	switch op {
	case "the user clicks the search button":
		win.PeerSearchButton.SetActive(!win.PeerSearchButton.GetActive())
		wait = 300 * time.Millisecond
	case "the user presses Escape":
		// GtkSearchEntry's stop-search, which GtkSearchBar answers by
		// leaving search mode.
		if !win.PeerSearchBar.GetSearchMode() {
			return
		}
		win.PeerSearchBar.SetSearchMode(false)
		wait = 300 * time.Millisecond
	case "the user types alpha", "the user types a space", "the user clears the search entry":
		if !win.PeerSearchBar.GetSearchMode() {
			return
		}
		text := map[string]string{"the user types alpha": "alpha", "the user types a space": " ", "the user clears the search entry": ""}[op]
		// Wait for GtkSearchEntry's delayed search-changed itself, not a
		// fixed time, so a loaded machine can't end the step early. Setting
		// the same text emits nothing.
		w.hookSearch(win)
		changed := win.PeerSearchEntry.GetText() != text
		before := w.searchChanged
		win.PeerSearchEntry.SetText(text)
		ctx := glib.MainContextDefault()
		for start := time.Now(); changed && w.searchChanged == before && time.Since(start) < 5*time.Second; {
			if !ctx.Iteration(false) {
				time.Sleep(time.Millisecond)
			}
		}
		wait = 300 * time.Millisecond
	case "the peer search action runs":
		win.OpenPeerSearch()
		wait = 300 * time.Millisecond
	case "the app shows bravo's page":
		w.shown = fvSearchBravo
		w.showOK = win.ShowPage(fvSearchBravo)
		wait = 300 * time.Millisecond
	case "the window closes":
		win.MainWindow.Close()
		w.shown = ""
	case "the window opens":
		if win != nil {
			return
		}
		a.onAppActivate(fvSearchCtx)
	}
	fvSearchPump(wait)

	win = a.win
	if win == nil {
		return
	}
	searching := win.PeerSearchBar.GetSearchMode()
	text := win.PeerSearchEntry.GetText()
	p.check("ButtonMatchesBar", win.PeerSearchButton.GetActive() == searching,
		"search button active = %v, search bar open = %v\n%v", win.PeerSearchButton.GetActive(), searching, trace)
	if !searching {
		p.check("ClosedSearchClears", text == "" && win.peerQuery == "",
			"search bar closed with entry text %q and query %q\n%v", text, win.peerQuery, trace)
	}
	p.check("QueryMatchesEntry", win.peerQuery == strings.TrimSpace(text),
		"query %q, entry text %q\n%v", win.peerQuery, text, trace)
	want := sidebarNames(sidebarLayout(func(yield func(string) bool) {
		for name := range win.pages {
			if !yield(name) {
				return
			}
		}
	}, w.status, win.showOffline, win.peerQuery))
	p.check("StackFollowsQuery", slices.Equal(win.stackOrder, want),
		"query %q: stack %v, layout %v\n%v", win.peerQuery, win.stackOrder, want, trace)
	if w.shown != "" {
		p.check("ShownPageVisible", w.showOK && slices.Contains(win.stackOrder, w.shown) && win.PeersStack.GetVisibleChildName() == w.shown,
			"ShowPage(%q) returned %v, and the stack shows %q and holds %v\n%v", w.shown, w.showOK, win.PeersStack.GetVisibleChildName(), win.stackOrder, trace)
		w.shown = ""
	}
}

func (w *fvSearchWorld) fingerprint() string {
	win := w.a.win
	if win == nil {
		return "closed"
	}
	return fmt.Sprintf("search=%v button=%v text=%q query=%q visible=%q", win.PeerSearchBar.GetSearchMode(), win.PeerSearchButton.GetActive(), win.PeerSearchEntry.GetText(), win.peerQuery, win.PeersStack.GetVisibleChildName())
}

func (w *fvSearchWorld) done() {
	if w.a.win != nil {
		w.a.win.MainWindow.Close()
	}
	fvSearchPump(0)
}

var (
	fvSearchID  int
	fvSearchCtx context.Context
)

func TestFVPeerSearch(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 4
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	fvSearchCtx = t.Context()

	props := fvNewProps(t, []string{"ButtonMatchesBar", "ClosedSearchClears", "QueryMatchesEntry", "StackFollowsQuery", "ShownPageVisible"})
	fvExplore(t, depth, fvSearchOps,
		func() *fvSearchWorld {
			fvSearchID++
			a := &App{app: newTestApp(t, "fv-search-"+strconv.Itoa(fvSearchID)), files: new(tsutil.Files), profiles: new(tsutil.Profiles)}
			w := &fvSearchWorld{props: props, a: a, status: fvSearchStatus()}
			a.update(w.status)
			a.onAppActivate(fvSearchCtx)
			fvSearchPump(0)
			return w
		},
		func(w *fvSearchWorld, op string, seq []string) { w.step(op, seq) },
		(*fvSearchWorld).fingerprint, (*fvSearchWorld).done)
	props.report()
}
