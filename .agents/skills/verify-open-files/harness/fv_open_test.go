package ui

// Explores every sequence of steps in the GApplication::open workflow up
// to the bound against the real fileArray, App.openFiles, and
// showSendFiles: files opened with Trayscale, the wait for an online
// status returning or timing out, the user picking a peer and answering
// the send dialog, and each file push finishing at a fake LocalAPI.
// After each step the harness runs the main loop until it is idle. Run
// by .agents/skills/verify-open-files/scripts/check-open-files.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/listmodels"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/util/set"
)

// fvPush is one file push the fake LocalAPI is holding.
type fvPush struct {
	peer, name string
	release    chan struct{}
}

// fvPushes is the fake LocalAPI's file-put endpoint. Each push waits
// until the harness releases it.
type fvPushes struct {
	mu   sync.Mutex
	held []*fvPush
	done []string
}

func (s *fvPushes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/localapi/v0/file-put/")
	if r.Method != "PUT" || !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	peer, name, _ := strings.Cut(rest, "/")
	p := &fvPush{peer: peer, name: name, release: make(chan struct{})}
	s.mu.Lock()
	s.held = append(s.held, p)
	s.mu.Unlock()
	select {
	case <-p.release:
	case <-r.Context().Done():
		return
	}
	s.mu.Lock()
	s.done = append(s.done, peer+"/"+name)
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (s *fvPushes) heldCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.held)
}

// releaseFirst lets the first held push, in name order, finish.
func (s *fvPushes) releaseFirst() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.held) == 0 {
		return
	}
	slices.SortFunc(s.held, func(a, b *fvPush) int { return strings.Compare(a.peer+a.name, b.peer+b.name) })
	close(s.held[0].release)
	s.held = s.held[1:]
}

func (s *fvPushes) doneCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.done)
}

func (s *fvPushes) doneList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(slices.Values(s.done))
}

func (s *fvPushes) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.held {
		close(p.release)
	}
	s.held, s.done = nil, nil
}

// fvLog captures the slog records openFiles writes.
type fvLog struct {
	mu   sync.Mutex
	msgs []string
}

func (l *fvLog) add(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, msg)
}

func (l *fvLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.msgs, msg)
}

func (l *fvLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = nil
}

var fvOpenOps = []string{
	"the user opens one file with Trayscale",
	"the user opens two files with Trayscale",
	"tailscaled comes online",
	"the wait for online times out",
	"the user picks peer2",
	"the user presses Select",
	"the user cancels the dialog",
	"a file push finishes",
}

type fvOpenWorld struct {
	props  *fvProps
	a      *App
	srv    *fvPushes
	logged *fvLog
	dir    string

	// Ghosts.
	opened    bool // the files were opened
	waiting   bool // the wait for online hasn't returned
	timeout   context.CancelFunc
	statuses  chan *tsutil.IPNStatus
	files     []string
	finalized *int
	gaveUp    bool
	answered  bool
	chosen    string // the peer the dialog was answered with
	pushed    int    // pushes finished
}

func fvOpenStatus() *tsutil.IPNStatus {
	peers := map[tailcfg.StableNodeID]tailcfg.NodeView{}
	targets := set.Set[tailcfg.StableNodeID]{}
	for _, name := range []string{"peer1", "peer2"} {
		id := tailcfg.StableNodeID(name)
		peers[id] = (&tailcfg.Node{StableID: id, Name: name + ".example.ts.net.", ComputedName: name, ComputedNameWithHost: name}).View()
		targets.Add(id)
	}
	return &tsutil.IPNStatus{State: ipn.Running, Prefs: ipn.NewPrefs().View(), Peers: peers, FileTargets: targets}
}

// fvOpenPump runs the main loop until it is idle and until reports
// true, for at most two seconds.
func fvOpenPump(until func() bool) {
	ctx := glib.MainContextDefault()
	start := time.Now()
	idle := 0
	for (idle < 20 || (until != nil && !until())) && time.Since(start) < 2*time.Second {
		if ctx.Iteration(false) {
			idle = 0
			continue
		}
		idle++
		time.Sleep(time.Millisecond)
	}
}

// fvSendDialog returns the open dialog, borrowed, if there is one.
func fvSendDialog() *adw.Dialog {
	windows := gtk.WindowGetToplevels()
	defer gutil.Obj(windows).Unref()
	var found *adw.Dialog
	for _, obj := range listmodels.Objects(windows) {
		w := gutil.MustCast[gtk.Widget](obj, gtk.WidgetGLibType())
		for c := range gutil.WidgetChildren(w) {
			if d, ok := gutil.Cast[adw.Dialog](c, adw.DialogGLibType()); ok && found == nil {
				found = d
			}
		}
	}
	return found
}

// fvInDialog calls f on each widget in the open dialog, and reports
// whether there is one.
func fvInDialog(f func(*gtk.Widget)) bool {
	d := fvSendDialog()
	if d == nil {
		return false
	}
	for c := range gutil.WidgetChildren(&d.Widget) {
		f(c)
	}
	return true
}

// inFlight is how many pushes the user asked for haven't finished.
func (w *fvOpenWorld) inFlight() int {
	if w.chosen == "" {
		return 0
	}
	return len(w.files) - w.pushed
}

func (w *fvOpenWorld) step(op string, seq []string) {
	p, a := w.props, w.a
	trace := strings.Join(seq, "\n")
	switch op {
	case "the user opens one file with Trayscale", "the user opens two files with Trayscale":
		if w.opened {
			return
		}
		w.opened, w.waiting = true, true
		n := 1
		if strings.Contains(op, "two") {
			n = 2
		}
		var raw []*gio.FileBase
		for i := range n {
			name := "file" + strconv.Itoa(i)
			path := filepath.Join(w.dir, name)
			if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
				p.t.Fatal(err)
			}
			f := gio.FileNewForPath(path)
			track(w.finalized, f)
			raw = append(raw, f)
			w.files = append(w.files, name)
		}
		timeout, cancel := context.WithCancel(fvOpenCtx)
		w.timeout = cancel
		w.statuses = make(chan *tsutil.IPNStatus, 1)
		// ConnectOpen's handler calls fileArray, which takes a
		// reference, and GTK then releases the files it passed in.
		// onAppOpen passes Bus.Online, which returns a status once
		// one is online, or the wait's error.
		a.openFiles(fvOpenCtx, fvOpenedFiles(raw), func(wait context.Context) (*tsutil.IPNStatus, error) {
			select {
			case s := <-w.statuses:
				return s, nil
			case <-wait.Done():
				return nil, wait.Err()
			case <-timeout.Done():
				return nil, context.DeadlineExceeded
			}
		})
		fvOpenPump(nil)
	case "tailscaled comes online":
		if !w.waiting {
			return
		}
		w.waiting = false
		w.statuses <- fvOpenStatus()
		fvOpenPump(func() bool { return fvSendDialog() != nil })
	case "the wait for online times out":
		if !w.waiting {
			return
		}
		w.waiting, w.gaveUp = false, true
		w.timeout()
		fvOpenPump(func() bool { return w.logged.has("send opened files") })
	case "the user picks peer2":
		// The rows are sorted by name.
		if w.answered || !fvInDialog(func(c *gtk.Widget) {
			if lb, ok := gutil.Cast[gtk.ListBox](c, gtk.ListBoxGLibType()); ok {
				if row := lb.GetRowAtIndex(1); row != nil {
					lb.SelectRow(row)
					row.Unref()
				}
			}
		}) {
			return
		}
		fvOpenPump(nil)
	case "the user presses Select", "the user cancels the dialog":
		label := "Select"
		if op == "the user cancels the dialog" {
			label = "Cancel"
		}
		// The peer the dialog shows as selected, which GTK may have
		// selected itself when it focused the list.
		selected := ""
		if w.answered || !fvInDialog(func(c *gtk.Widget) {
			if lb, ok := gutil.Cast[gtk.ListBox](c, gtk.ListBoxGLibType()); ok {
				if row := lb.GetSelectedRow(); row != nil {
					if r, ok := gutil.Cast[adw.PreferencesRow](row, adw.PreferencesRowGLibType()); ok {
						selected = r.GetTitle()
					}
					row.Unref()
				}
			}
		}) {
			return
		}
		fvInDialog(func(c *gtk.Widget) {
			if b, ok := gutil.Cast[gtk.Button](c, gtk.ButtonGLibType()); ok && b.GetLabel() == label {
				gobject.SignalEmitByName(gutil.Obj(b), "clicked")
			}
		})
		w.answered = true
		if label == "Select" {
			w.chosen = selected
		}
		want := w.inFlight()
		fvOpenPump(func() bool {
			return w.srv.heldCount() >= want && a.spinnum >= want && (want > 0 || *w.finalized == len(w.files))
		})
	case "a file push finishes":
		if w.inFlight() == 0 {
			return
		}
		before := w.srv.doneCount()
		w.srv.releaseFirst()
		w.pushed++
		want := w.inFlight()
		fvOpenPump(func() bool {
			return w.srv.doneCount() > before && a.spinnum <= want && (want > 0 || *w.finalized == len(w.files))
		})
	}

	dialog := fvSendDialog() != nil
	p.check("NoDialogBeforeOnline", !(dialog && (w.waiting || w.gaveUp)),
		"a send dialog is open, but the wait for online hasn't returned a status\n%v", trace)
	p.check("GiveUpReleasesFiles", !w.gaveUp || (*w.finalized == len(w.files) && w.logged.has("send opened files")),
		"the wait gave up: %d of %d files released, error logged = %v\n%v", *w.finalized, len(w.files), w.logged.has("send opened files"), trace)
	p.check("FilesHeldWhilePushing", w.inFlight() == 0 || *w.finalized == 0,
		"%d of %d files released with %d pushes still running\n%v", *w.finalized, len(w.files), w.inFlight(), trace)
	ended := w.answered && w.inFlight() == 0
	p.check("FilesReleasedWhenDone", !ended || *w.finalized == len(w.files),
		"the dialog was answered and every push finished, but %d of %d files are released\n%v", *w.finalized, len(w.files), trace)
	p.check("SpinnerCountsPushes", a.spinnum == w.inFlight(),
		"spinnum = %d with %d pushes running\n%v", a.spinnum, w.inFlight(), trace)
	got := w.srv.doneList()
	if w.chosen != "" && w.inFlight() == 0 {
		var all []string
		for _, f := range w.files {
			all = append(all, w.chosen+"/"+f)
		}
		p.check("PushesGoToChosenPeer", slices.Equal(got, all), "pushes finished %v, want %v\n%v", got, all, trace)
	} else {
		p.check("PushesGoToChosenPeer", len(got) == w.pushed, "%d pushes finished, want %d\n%v", len(got), w.pushed, trace)
	}
}

func (w *fvOpenWorld) fingerprint() string {
	selected := ""
	fvInDialog(func(c *gtk.Widget) {
		if lb, ok := gutil.Cast[gtk.ListBox](c, gtk.ListBoxGLibType()); ok {
			if row := lb.GetSelectedRow(); row != nil {
				selected = strconv.Itoa(int(row.GetIndex()))
				row.Unref()
			}
		}
	})
	return fmt.Sprintf("opened=%v waiting=%v gaveUp=%v answered=%v files=%d selected=%q chosen=%q pushed=%d finalized=%d spin=%d dialog=%v",
		w.opened, w.waiting, w.gaveUp, w.answered, len(w.files), selected, w.chosen, w.pushed, *w.finalized, w.a.spinnum, fvSendDialog() != nil)
}

func (w *fvOpenWorld) done() {
	if w.timeout != nil {
		w.timeout()
	}
	if d := fvSendDialog(); d != nil {
		d.Close()
	}
	w.srv.reset()
	fvOpenPump(func() bool { return *w.finalized == len(w.files) && w.a.spinnum == 0 && fvSendDialog() == nil })
}

// fvOpenedFiles is the GApplication::open handler: fileArray copies the
// C array and takes a reference, then the caller releases its own.
func fvOpenedFiles(raw []*gio.FileBase) []*gio.FileBase {
	ptrs := make([]uintptr, len(raw))
	for i, f := range raw {
		ptrs[i] = f.GoPointer()
	}
	opened := fileArray(uintptr(unsafe.Pointer(&ptrs[0])), int32(len(ptrs)))
	for _, f := range raw {
		gutil.Obj(f).Unref()
	}
	return opened
}

var (
	fvOpenID  int
	fvOpenCtx context.Context
)

func TestFVOpenFiles(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 5
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	fvOpenCtx = t.Context()

	sock := filepath.Join(t.TempDir(), "tailscaled.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := new(fvPushes)
	hs := &http.Server{Handler: srv}
	go hs.Serve(l)
	t.Cleanup(func() { hs.Close() })
	tsutil.FVUseSocket(sock)

	logged := new(fvLog)
	fvCaptureLog(t, logged)

	props := fvNewProps(t, []string{"NoDialogBeforeOnline", "GiveUpReleasesFiles", "FilesHeldWhilePushing", "FilesReleasedWhenDone", "SpinnerCountsPushes", "PushesGoToChosenPeer"})
	fvExplore(t, depth, fvOpenOps,
		func() *fvOpenWorld {
			fvOpenID++
			srv.reset()
			logged.reset()
			a := &App{app: newTestApp(t, "fv-open-"+strconv.Itoa(fvOpenID))}
			return &fvOpenWorld{props: props, a: a, srv: srv, logged: logged, dir: t.TempDir(), finalized: new(int)}
		},
		func(w *fvOpenWorld, op string, seq []string) { w.step(op, seq) },
		(*fvOpenWorld).fingerprint, (*fvOpenWorld).done)
	props.report()
}
