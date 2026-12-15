package ui

// Explores every sequence of profile lists from tailscaled and picks in
// the window's profile drop-down up to the bound against the real App
// and MainWindow. Each list goes through App.update, as Profiles.New
// sends it. A pick sets the drop-down's selection as GtkDropDown does
// when the user chooses a row. Profile switches go to a fake LocalAPI
// that records them. Run by
// .agents/skills/verify-profile-dropdown/scripts/check-profile-dropdown.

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

	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
)

// fvDropSwitches records the profile switches the fake LocalAPI got.
type fvDropSwitches struct {
	mu  sync.Mutex
	ids []ipn.ProfileID
}

func (s *fvDropSwitches) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, ok := strings.CutPrefix(r.URL.Path, "/localapi/v0/profiles/")
	if r.Method != "POST" || !ok || id == "" || id == "current" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.mu.Lock()
	s.ids = append(s.ids, ipn.ProfileID(id))
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *fvDropSwitches) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ids)
}

var (
	fvDropA  = ipn.LoginProfile{ID: "A", Name: "alice@example.com"}
	fvDropB  = ipn.LoginProfile{ID: "B", Name: "bob@example.com"}
	fvDropC  = ipn.LoginProfile{ID: "C", Name: "carol@example.com"}
	fvDropA2 = ipn.LoginProfile{ID: "A2", Name: "alice@example.com"} // alice on a second tailnet
)

var fvDropLists = map[string]*tsutil.ProfileStatus{
	"tailscaled lists A and B with A current":          {Profile: fvDropA, Profiles: []ipn.LoginProfile{fvDropA, fvDropB}},
	"tailscaled lists A and B with B current":          {Profile: fvDropB, Profiles: []ipn.LoginProfile{fvDropA, fvDropB}},
	"tailscaled lists C, B, and A with A current":      {Profile: fvDropA, Profiles: []ipn.LoginProfile{fvDropC, fvDropB, fvDropA}},
	"tailscaled lists only A":                          {Profile: fvDropA, Profiles: []ipn.LoginProfile{fvDropA}},
	"tailscaled lists A and A2, same name, A2 current": {Profile: fvDropA2, Profiles: []ipn.LoginProfile{fvDropA, fvDropA2}},
}

var fvDropOps = func() []string {
	ops := slices.Sorted(func(yield func(string) bool) {
		for k := range fvDropLists {
			if !yield(k) {
				return
			}
		}
	})
	for i := range 3 {
		ops = append(ops, fmt.Sprintf("the user picks row %d", i))
	}
	return ops
}()

// fvDropListed remembers the documented EachProfileListed failure.
// The known finding is one row for A and A2 with A2 current. A
// different mismatch is a new break, so it is stored on fvProps
// instead of here.
type fvDropListed struct {
	sawDup bool
	why    string
}

type fvDropWorld struct {
	props  *fvProps
	a      *App
	sw     *fvDropSwitches
	last   *tsutil.ProfileStatus
	listed *fvDropListed
}

func fvDropPump(wait time.Duration) {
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

func (w *fvDropWorld) rows() []string {
	m := w.a.win.profileSortModel
	rows := make([]string, m.GetNItems())
	for i := range rows {
		obj := m.GetObject(uint32(i))
		rows[i] = gtk.StringObjectNewFromInternalPtr(obj.GoPointer()).GetString()
		obj.Unref()
	}
	return rows
}

func (w *fvDropWorld) step(op string, seq []string) {
	p, a := w.props, w.a
	trace := strings.Join(seq, "\n")
	before := w.sw.count()
	dd := a.win.ProfileDropDown

	if status, ok := fvDropLists[op]; ok {
		a.update(status)
		w.last = status
		fvDropPump(100 * time.Millisecond)
		p.check("ListNeverSwitches", w.sw.count() == before,
			"a profile list from tailscaled sent %d profile switches\n%v", w.sw.count()-before, trace)
		names := make([]string, len(status.Profiles))
		for i, pr := range status.Profiles {
			names[i] = pr.Name
		}
		slices.Sort(names)
		rows := w.rows()
		if fvDropDupList(status) {
			w.listed.sawDup = true
		}
		switch {
		case slices.Equal(rows, names):
			p.check("EachProfileListed", true, "")
		case fvDropDocumentedRows(status, rows):
			// Not recorded yet. A later mismatch that is not this row
			// must stay the failure report() prints.
			if w.listed.why == "" {
				w.listed.why = fmt.Sprintf("profiles %v are listed as rows %v\n%s", names, rows, trace)
			}
		default:
			p.check("EachProfileListed", false,
				"profiles %v are listed as rows %v\n%v", names, rows, trace)
		}
	} else {
		i, _ := strconv.Atoi(strings.TrimPrefix(op, "the user picks row "))
		rows := w.rows()
		if w.last == nil || i >= len(rows) || uint32(i) == dd.GetSelected() {
			return
		}
		dd.SetSelected(uint32(i))
		fvDropPump(150 * time.Millisecond)
		var match []ipn.LoginProfile
		for _, pr := range w.last.Profiles {
			if pr.Name == rows[i] {
				match = append(match, pr)
			}
		}
		// A row shared by two profiles is EachProfileListed's problem.
		if len(match) == 1 {
			w.sw.mu.Lock()
			got := slices.Clone(w.sw.ids[before:])
			w.sw.mu.Unlock()
			var want []ipn.LoginProfile
			if match[0].ID != w.last.Profile.ID {
				want = match
			}
			p.check("PickSwitchesToRow", len(got) == len(want) && (len(want) == 0 || got[0] == want[0].ID),
				"picking row %q sent switches %v, want one to %v\n%v", rows[i], got, want, trace)
		}
		return
	}

	sel := dd.GetSelected()
	rows := w.rows()
	p.check("CurrentProfileSelected", int(sel) < len(rows) && rows[sel] == w.last.Profile.Name,
		"after a list with %s current, the drop-down selects row %d of %v\n%v", w.last.Profile.ID, sel, rows, trace)
}

func (w *fvDropWorld) fingerprint() string {
	var cur ipn.ProfileID
	if w.last != nil {
		cur = w.last.Profile.ID
	}
	return fmt.Sprintf("rows=%v sel=%d cur=%s", w.rows(), w.a.win.ProfileDropDown.GetSelected(), cur)
}

func (w *fvDropWorld) done() {
	w.a.win.MainWindow.Close()
	fvDropPump(0)
}

var (
	fvDropID     int
	fvDropCtx    context.Context
	fvDropServer = new(fvDropSwitches)
)

func TestFVProfileDropDown(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 4
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	fvDropCtx = t.Context()

	sock := filepath.Join(t.TempDir(), "tailscaled.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: fvDropServer}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	tsutil.FVUseSocket(sock)

	props := fvNewProps(t, []string{"ListNeverSwitches", "EachProfileListed", "PickSwitchesToRow", "CurrentProfileSelected"})
	listed := &fvDropListed{}
	fvExplore(t, depth, fvDropOps,
		func() *fvDropWorld {
			fvDropID++
			a := &App{app: newTestApp(t, "fv-drop-"+strconv.Itoa(fvDropID)), files: new(tsutil.Files), profiles: new(tsutil.Profiles)}
			a.onAppActivate(fvDropCtx)
			fvDropPump(0)
			return &fvDropWorld{props: props, a: a, sw: fvDropServer, listed: listed}
		},
		func(w *fvDropWorld, op string, seq []string) { w.step(op, seq) },
		(*fvDropWorld).fingerprint, (*fvDropWorld).done)
	// The known finding stays known only for its one counterexample.
	// Anything else already in failed is a new break.
	if _, bad := props.failed["EachProfileListed"]; !bad && (listed.why != "" || listed.sawDup) {
		for _, k := range fvDropKnown {
			props.known[k] = true
		}
		if listed.why != "" {
			props.check("EachProfileListed", false, "%s", listed.why)
		}
	}
	props.report()
}

// fvDropDupList is the list in Findings: A and A2, same name, A2 current.
func fvDropDupList(status *tsutil.ProfileStatus) bool {
	if status == nil || status.Profile.ID != fvDropA2.ID || len(status.Profiles) != 2 {
		return false
	}
	a, a2 := status.Profiles[0], status.Profiles[1]
	return a.ID == fvDropA.ID && a2.ID == fvDropA2.ID && a.Name == a2.Name
}

// fvDropDocumentedRows is that list shown as one row of the shared name.
func fvDropDocumentedRows(status *tsutil.ProfileStatus, rows []string) bool {
	return fvDropDupList(status) && len(rows) == 1 && rows[0] == fvDropA.Name
}

// fvDropKnown are the findings in SKILL.md. EachProfileListed is applied
// only when the counterexample is fvDropDocumentedRows.
var fvDropKnown = []string{"EachProfileListed"}
