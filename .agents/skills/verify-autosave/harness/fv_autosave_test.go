package ui

// Explores every sequence of arrivals, profile switches, Files pushes,
// LocalAPI failures, and auto-save folder changes up to the bound
// against the real App.update, maybeAutoSaveFiles, saveFile,
// deleteSaved, retryPendingDeletes, and pendingDeletes. A fake LocalAPI
// stands in for tailscaled with two profiles, A and B, that can each
// have the file x waiting. After each step the harness waits until no
// save is in flight and the main loop is idle, so it checks the
// bookkeeping across pushes, not races between saves, which
// .agents/fv/profiles-and-files/ProfilesAndFiles.tla covers. Run by
// .agents/skills/verify-autosave/scripts/check-autosave.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"deedles.dev/trayscale/internal/metadata"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
)

// fvTailscaled is the fake LocalAPI's state. Its lock is held by each
// request, so the harness reads it between steps.
type fvTailscaled struct {
	mu      sync.Mutex
	current ipn.ProfileID
	moves   int                     // profile switches so far
	waiting map[ipn.ProfileID]int64 // size of x, or 0 when it isn't waiting
	failGet bool                    // reading a waiting file fails
	// switchArmed switches profiles just before the next delete's
	// profile check, after a save read its file.
	switchArmed bool
	afterGet    int // profile checks since a read while switchArmed
	gets        map[ipn.ProfileID]int
	deletes     []string // "profile/name", or "unchecked/name" when Delete skipped its profile check
	// seenRead is a waiting-file GET. readOK means that GET returned
	// the file. checksSinceRead counts current-profile GETs after it.
	// A save's Delete is the second of those. One check after a
	// successful read means Delete skipped its own check.
	seenRead        bool
	readOK          bool
	checksSinceRead int
}

func (ts *fvTailscaled) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/localapi/v0/profiles/current":
		if ts.switchArmed && ts.afterGet > 0 {
			ts.afterGet++
			if ts.afterGet == 3 {
				// Open's second check passed; this is Delete's.
				ts.current = fvOther(ts.current)
				ts.moves++
				ts.switchArmed, ts.afterGet = false, 0
			}
		}
		ts.checksSinceRead++
		json.NewEncoder(w).Encode(ipn.LoginProfile{ID: ts.current})
	case strings.HasPrefix(path, "/localapi/v0/files/"):
		name := strings.TrimPrefix(path, "/localapi/v0/files/")
		size := ts.waiting[ts.current]
		if name != "x" || size == 0 {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		switch r.Method {
		case "GET":
			ts.seenRead = true
			ts.readOK = !ts.failGet
			ts.checksSinceRead = 0
			ts.gets[ts.current]++
			if ts.failGet {
				http.Error(w, "fv: read failed", http.StatusInternalServerError)
				return
			}
			if ts.switchArmed {
				ts.afterGet = 1
			}
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			w.Write([]byte(strings.Repeat("x", int(size))))
		case "DELETE":
			// Open's check after a successful read, then Delete's
			// check, is two profile GETs. One means Delete skipped
			// its check and the name was removed from whatever
			// profile was current.
			skipped := ts.seenRead && ts.readOK && ts.checksSinceRead < 2
			label := string(ts.current) + "/x"
			if skipped {
				label = "unchecked/x"
			}
			ts.deletes = append(ts.deletes, label)
			ts.waiting[ts.current] = 0
			ts.seenRead, ts.readOK, ts.checksSinceRead = false, false, 0
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func fvOther(p ipn.ProfileID) ipn.ProfileID {
	if p == "A" {
		return "B"
	}
	return "A"
}

// fvLogCounter counts the auto-save folder warnings.
type fvLogCounter struct{ dirBad atomic.Int32 }

func (c *fvLogCounter) Enabled(context.Context, slog.Level) bool { return true }
func (c *fvLogCounter) Handle(_ context.Context, r slog.Record) error {
	if os.Getenv("FV_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "log:", r.Message)
		r.Attrs(func(a slog.Attr) bool { fmt.Fprintln(os.Stderr, "   ", a); return true })
	}
	if r.Message == "taildrop auto-save directory unavailable" {
		c.dirBad.Add(1)
	}
	return nil
}
func (c *fvLogCounter) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *fvLogCounter) WithGroup(string) slog.Handler      { return c }

type fvSaveWorld struct {
	props *fvProps
	a     *App
	ts    *fvTailscaled
	dir   string
	logs  *fvLogCounter
	dirOK bool
	moves int // ts.moves at the last push

	// Ghosts.
	failed    map[ipn.ProfileID]bool // x's auto-save from that profile failed while it stayed waiting there
	pending   map[ipn.ProfileID]int  // the arrival of x in each profile whose save left its delete for later, or 0
	gen       map[ipn.ProfileID]int  // arrivals of x in each profile
	badSpells int                    // times the folder went missing
	logsOwed  int                    // pushes that should have logged a missing folder
	loggedBad bool                   // a push already logged this bad path
}

var fvSaveOps = []string{
	"x arrives and Files pushes",
	"another client takes x and Files pushes",
	"another client switches profiles and Files pushes",
	"another client switches profiles before Files looks",
	"x is taken and sent again before Files looks",
	"Files pushes the current list",
	"reading a waiting file starts or stops failing",
	"the next save's delete lands after a switch",
	"the auto-save folder is removed or comes back",
}

var (
	fvSaveSettings *gio.Settings
	fvSaveLogs     = new(fvLogCounter)
)

func fvNewSaveWorld(t *testing.T, props *fvProps) *fvSaveWorld {
	ts := &fvTailscaled{current: "A", waiting: map[ipn.ProfileID]int64{}, gets: map[ipn.ProfileID]int{}}
	fvSaveServer.Store(ts)
	root := t.TempDir()
	w := &fvSaveWorld{
		props: props, ts: ts, dir: filepath.Join(root, "Downloads"), logs: fvSaveLogs, dirOK: true,
		failed: map[ipn.ProfileID]bool{}, gen: map[ipn.ProfileID]int{}, pending: map[ipn.ProfileID]int{},
	}
	if err := os.Mkdir(w.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fvSaveSettings.SetString("taildrop-auto-save-dir", w.dir)
	w.logs.dirBad.Store(0)
	// Tailscale is running: App.update drops a FileStatus while offline.
	w.a = &App{settings: fvSaveSettings, files: new(tsutil.Files), online: true}
	return w
}

var fvSaveServer atomic.Pointer[fvTailscaled]

// settle waits until no save is in flight and the main loop is idle.
func (w *fvSaveWorld) settle(seq []string) {
	ctx := glib.MainContextDefault()
	deadline := time.Now().Add(10 * time.Second)
	idle := 0
	for idle < 4 {
		if time.Now().After(deadline) {
			panic("a save did not finish within 10s:\n" + strings.Join(seq, "\n"))
		}
		busy := false
		w.a.autoSaving.Range(func(any, any) bool { busy = true; return false })
		if ctx.Iteration(false) || busy {
			idle = 0
			continue
		}
		idle++
		time.Sleep(time.Millisecond)
	}
}

func (w *fvSaveWorld) saved() int {
	entries, _ := os.ReadDir(w.dir)
	return len(entries)
}

func (w *fvSaveWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	ts := w.ts
	push := false
	ts.mu.Lock()
	switch op {
	case "x arrives and Files pushes":
		if ts.waiting[ts.current] == 0 {
			ts.waiting[ts.current] = 1
			w.gen[ts.current]++
		}
		push = true
	case "another client takes x and Files pushes":
		ts.waiting[ts.current] = 0
		push = true
	case "another client switches profiles and Files pushes":
		ts.current = fvOther(ts.current)
		ts.moves++
		push = true
	case "another client switches profiles before Files looks":
		ts.current = fvOther(ts.current)
		ts.moves++
	case "x is taken and sent again before Files looks":
		// Same name and size, so the list looks unchanged.
		if ts.waiting[ts.current] != 0 {
			w.gen[ts.current]++
		}
	case "Files pushes the current list":
		push = true
	case "reading a waiting file starts or stops failing":
		ts.failGet = !ts.failGet
	case "the next save's delete lands after a switch":
		ts.switchArmed, ts.afterGet = true, 0
	case "the auto-save folder is removed or comes back":
		if w.dirOK {
			w.badSpells++
			os.Rename(w.dir, w.dir+".gone")
		} else {
			os.Rename(w.dir+".gone", w.dir)
		}
		w.dirOK = !w.dirOK
	}
	ts.mu.Unlock()
	if push {
		w.push(trace)
	}
	w.settle(seq)
	p.check("DirBadLoggedOnce", int(w.logs.dirBad.Load()) == w.logsOwed,
		"the missing folder was logged %d times over %d spells; %d pushes should have logged it\n%v", w.logs.dirBad.Load(), w.badSpells, w.logsOwed, trace)
}

func (w *fvSaveWorld) push(trace string) {
	p, ts := w.props, w.ts
	ts.mu.Lock()
	prof, size := ts.current, ts.waiting[ts.current]
	gets, deletes, failGet, armed, moves := ts.gets[prof], len(ts.deletes), ts.failGet, ts.switchArmed, ts.moves
	ts.mu.Unlock()
	var files []apitype.WaitingFile
	if size != 0 {
		files = []apitype.WaitingFile{{Name: "x", Size: size}}
	}
	if w.a.waiting != nil && w.a.waiting.Profile == prof && slices.Equal(w.a.waiting.Files, files) && moves == w.moves {
		// push doesn't pass on an unchanged list, unless a switch
		// reset Files since the last one.
		return
	}
	w.moves = moves
	// maybeAutoSaveFiles logs a missing folder once, until a later
	// push sees the folder present and clears autoSaveDirBad.
	if !w.dirOK {
		if !w.loggedBad {
			w.loggedBad = true
			w.logsOwed++
		}
	} else {
		w.loggedBad = false
	}
	if size == 0 {
		// A failure is forgotten once the file leaves the list, so a
		// later file of that name is tried.
		clear(w.failed)
	}
	savedBefore := w.saved()
	w.a.update(&tsutil.FileStatus{Profile: prof, Files: files})
	w.settle(nil)

	ts.mu.Lock()
	gotGet := ts.gets[prof] > gets
	newDeletes := slices.Clone(ts.deletes[deletes:])
	left := ts.waiting[prof]
	nowCur := ts.current
	ts.mu.Unlock()
	wrote := w.saved() > savedBefore
	p.check("PendingNotWrong", !slices.ContainsFunc(newDeletes, func(d string) bool { return d != string(prof)+"/x" }),
		"a delete was recorded as %v, not %v/x\n%v", newDeletes, prof, trace)

	if size == 0 {
		// take forgets a pending delete whose file is gone.
		delete(w.pending, prof)
		return
	}
	pendGen := w.pending[prof]
	pendingHere := pendGen != 0
	// A file whose auto-save failed only in the other profile is
	// still owed a save here; FailureScopedToProfile checks that.
	eachSaved := "AutoSaveEachWaitingFile"
	if w.failed[fvOther(prof)] {
		eachSaved = "FailureScopedToProfile"
	}
	switch {
	case !w.dirOK:
		p.check("DirMissingSavesNothing", !gotGet && !wrote && (pendingHere || len(newDeletes) == 0),
			"with the folder missing, a push read x %v, wrote %v, and deleted %v\n%v", gotGet, wrote, newDeletes, trace)
	case w.failed[prof]:
		p.check("FailedSaveNotRetried", !gotGet || pendingHere,
			"x's auto-save from %v failed and x stayed waiting, but a push read it again\n%v", prof, trace)
	case failGet:
		p.check(eachSaved, gotGet || pendingHere, "a push of %v with x waiting didn't try to save it\n%v", prof, trace)
		if gotGet && !pendingHere {
			w.failed[prof] = true
		}
	case armed:
		if gotGet {
			p.check("PendingKeptOnSwitch", left != 0 && nowCur != prof && wrote,
				"a save whose delete landed after a switch left x waiting = %v, wrote %v\n%v", left != 0, wrote, trace)
			w.pending[prof] = w.gen[prof]
		}
	default:
		p.check(eachSaved, left == 0 && (wrote || pendingHere),
			"a push of %v with x waiting left it waiting = %v and wrote %v\n%v", prof, left != 0, wrote, trace)
	}
	if pendingHere {
		p.check("PendingRetried", w.gen[prof] != pendGen || left == 0 && slices.Contains(newDeletes, string(prof)+"/x"),
			"%v's list came back with x, which a save left for later, and x is still waiting = %v\n%v", prof, left != 0, trace)
		p.check("PendingDeletesOnlySaved", w.gen[prof] == pendGen || !slices.Contains(newDeletes, string(prof)+"/x"),
			"the retry deleted arrival %d of x from %v, but the save was of arrival %d, so a file nobody saved is gone\n%v", w.gen[prof], prof, pendGen, trace)
		delete(w.pending, prof)
	}
}

func (w *fvSaveWorld) fingerprint() string {
	ts := w.ts
	ts.mu.Lock()
	defer ts.mu.Unlock()
	var shown string
	if w.a.waiting != nil {
		shown = fmt.Sprint(w.a.waiting.Profile, w.a.waiting.Files)
	}
	var failedKeys []string
	w.a.autoSaveFailed.Range(func(k, _ any) bool {
		file := k.(profileFile)
		failedKeys = append(failedKeys, string(file.profile)+"/"+file.name)
		return true
	})
	return fmt.Sprintf("reset=%v cur=%v wait=%v fail=%v armed=%v dir=%v shown=%q autoSaveFailed=%v bad=%q pending=%v ghost=%v/%v/%d",
		ts.moves != w.moves, ts.current, ts.waiting, ts.failGet, ts.switchArmed, w.dirOK, shown, failedKeys, w.a.autoSaveDirBad, w.a.pending.list, w.failed, fvPendingFresh(w), w.gen[ts.current])
}

// fvPendingFresh reports, for each profile with a pending delete,
// whether x there is still the arrival that was saved.
func fvPendingFresh(w *fvSaveWorld) map[ipn.ProfileID]bool {
	m := map[ipn.ProfileID]bool{}
	for p, g := range w.pending {
		m[p] = w.gen[p] == g
	}
	return m
}

func (w *fvSaveWorld) done() {}

func TestFVAutoSave(t *testing.T) {
	// GTK and the main loop stay on the thread that initialized them.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	depth := 5
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	// The app's schema, compiled into a scratch directory, with settings
	// kept in memory.
	schemas := t.TempDir()
	root, _ := filepath.Abs("../..")
	xml, _ := filepath.Glob(filepath.Join(root, "*.gschema.xml"))
	if len(xml) == 0 {
		t.Fatal("no gschema.xml at the repo root")
	}
	for _, f := range xml {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(schemas, filepath.Base(f)), data, 0o644)
	}
	if out, err := exec.Command("glib-compile-schemas", schemas).CombinedOutput(); err != nil {
		t.Skipf("glib-compile-schemas: %v: %s", err, out)
	}
	t.Setenv("GSETTINGS_SCHEMA_DIR", schemas)
	t.Setenv("GSETTINGS_BACKEND", "memory")
	requireGTK(t)
	fvSaveSettings = gio.NewSettings(metadata.AppID)
	fvSaveSettings.SetBoolean("taildrop-auto-save", true)

	sock := filepath.Join(t.TempDir(), "tailscaled.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fvSaveServer.Load().ServeHTTP(w, r) })}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	tsutil.FVUseSocket(sock)

	old := slog.Default()
	slog.SetDefault(slog.New(fvSaveLogs))
	t.Cleanup(func() { slog.SetDefault(old) })

	props := fvNewProps(t, []string{
		"AutoSaveEachWaitingFile", "FailureScopedToProfile", "FailedSaveNotRetried", "PendingKeptOnSwitch", "PendingRetried",
		"PendingNotWrong", "PendingDeletesOnlySaved", "DirMissingSavesNothing", "DirBadLoggedOnce",
	}, fvSaveKnown...)
	fvExplore(t, depth, fvSaveOps,
		func() *fvSaveWorld { return fvNewSaveWorld(t, props) },
		func(w *fvSaveWorld, op string, seq []string) { w.step(op, seq) },
		(*fvSaveWorld).fingerprint, (*fvSaveWorld).done)
	props.report()
}

// fvSaveKnown are the findings in SKILL.md.
var fvSaveKnown = []string{"PendingDeletesOnlySaved"}
