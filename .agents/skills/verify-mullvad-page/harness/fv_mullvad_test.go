package ui

// Explores every sequence of Mullvad exit node changes, peer searches,
// and Reveal calls up to the bound against the real MullvadPage, bound
// to a ViewStack in a shown window. After each step it runs the main
// loop until it is idle, then reads the page's rows back from GTK and
// compares them with the Mullvad nodes in the latest status. Run by
// .agents/skills/verify-mullvad-page/scripts/check-mullvad-page.

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/peersearch"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// fvMullvadNode is one Mullvad exit node's location and hostname.
type fvMullvadNode struct {
	id, code, country, city, host string
}

// The nodes and the variants a step can switch one to.
var (
	fvNYC  = fvMullvadNode{"n1", "US", "USA", "New York, NY", "us-nyc-wg-001"}
	fvNYC2 = fvMullvadNode{"n1", "US", "USA", "New York, NY", "us-nyc-wg-301"}
	fvCHI  = fvMullvadNode{"n2", "US", "USA", "Chicago, IL", "us-chi-wg-001"}
	fvFRA  = fvMullvadNode{"n2", "DE", "Germany", "Frankfurt", "de-fra-wg-001"}
	fvBER  = fvMullvadNode{"n3", "DE", "Germany", "Berlin", "de-ber-wg-001"}
)

func (n fvMullvadNode) view() tailcfg.NodeView {
	loc := &tailcfg.Location{Country: n.country, CountryCode: n.code, City: n.city, CityCode: strings.ToLower(n.city[:3])}
	hi := &tailcfg.Hostinfo{Hostname: n.host, Location: loc}
	node := &tailcfg.Node{
		StableID: tailcfg.StableNodeID(n.id),
		Name:     n.host + ".mullvad.ts.net.",
		Hostinfo: hi.View(),
		Tags:     []string{"tag:mullvad-exit-node"},
	}
	return node.View()
}

// fvChicagoThenNewYork is the city order for the one fixture of
// Chicago, IL and New York, NY. The page compares state, then city,
// then hostname, and IL comes before NY. Written out so this harness
// does not call splitCityState.
var fvChicagoThenNewYork = []string{"Chicago, IL", "New York, NY"}

// fvLiteralCityRows returns that fixture's rows in fvChicagoThenNewYork
// order, using each node's id and hostname. ok is false for any other
// set of cities.
func fvLiteralCityRows(ns []fvMullvadNode) (rows []string, ok bool) {
	if len(ns) != len(fvChicagoThenNewYork) {
		return nil, false
	}
	byCity := make(map[string]fvMullvadNode, len(ns))
	for _, n := range ns {
		if _, dup := byCity[n.city]; dup {
			return nil, false
		}
		byCity[n.city] = n
	}
	rows = make([]string, len(fvChicagoThenNewYork))
	for i, city := range fvChicagoThenNewYork {
		n, found := byCity[city]
		if !found {
			return nil, false
		}
		rows[i] = n.id + "|" + n.city + "|" + n.host
	}
	return rows, true
}

var fvMullvadOps = []string{
	"n1 leaves the tailnet or comes back",
	"n2 leaves the tailnet or comes back",
	"n3 leaves the tailnet or comes back",
	"n1's hostname changes",
	"n2 moves from Chicago to Frankfurt or back",
	"the exit node becomes n1",
	"the exit node becomes n3",
	"the exit node is turned off",
	"the user searches for usa",
	"the user searches for 301",
	"the user searches for zzz",
	"the user clears the search",
	"the app reveals n2",
}

type fvMullvadWorld struct {
	props *fvProps
	page  *MullvadPage
	stack *adw.ViewStack
	win   *gtk.Window

	// The tailnet.
	present map[string]bool
	nodes   map[string]fvMullvadNode
	exit    string
	// Nodes whose hostname or location changed while they were in the
	// tailnet.
	edited map[string]bool
	// The node the last Reveal asked for, if it was present.
	revealed string
}

func (w *fvMullvadWorld) status() *tsutil.IPNStatus {
	prefs := &ipn.Prefs{WantRunning: true}
	s := &tsutil.IPNStatus{State: ipn.Running, Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView)}
	for id, n := range w.nodes {
		if w.present[id] {
			s.Peers[tailcfg.StableNodeID(id)] = n.view()
		}
	}
	if w.exit != "" {
		prefs.ExitNodeID = tailcfg.StableNodeID(w.exit)
	}
	s.Prefs = prefs.View()
	self := &tailcfg.Node{StableID: "self", CapMap: tailcfg.NodeCapMap{"mullvad": nil}}
	tsutil.FVSetSelf(s, self.View())
	return s
}

func fvMullvadPump(wait time.Duration) {
	ctx := glib.MainContextDefault()
	start := time.Now()
	idle := 0
	for (idle < 5 || time.Since(start) < wait) && time.Since(start) < 5*time.Second {
		if ctx.Iteration(false) {
			idle = 0
			continue
		}
		idle++
		time.Sleep(time.Millisecond)
	}
}

func (w *fvMullvadWorld) step(op string, seq []string) {
	page := w.page
	trace := strings.Join(seq, "\n")
	wait := time.Duration(0)
	w.revealed = ""
	switch op {
	case "n1 leaves the tailnet or comes back", "n2 leaves the tailnet or comes back", "n3 leaves the tailnet or comes back":
		id := op[:2]
		w.present[id] = !w.present[id]
		if !w.present[id] {
			delete(w.edited, id)
		}
		page.Update(w.status())
	case "n1's hostname changes":
		if w.nodes["n1"] == fvNYC {
			w.nodes["n1"] = fvNYC2
		} else {
			w.nodes["n1"] = fvNYC
		}
		w.edited["n1"] = w.edited["n1"] || w.present["n1"]
		page.Update(w.status())
	case "n2 moves from Chicago to Frankfurt or back":
		if w.nodes["n2"] == fvCHI {
			w.nodes["n2"] = fvFRA
		} else {
			w.nodes["n2"] = fvCHI
		}
		w.edited["n2"] = w.edited["n2"] || w.present["n2"]
		page.Update(w.status())
	case "the exit node becomes n1", "the exit node becomes n3":
		w.exit = op[len(op)-2:]
		page.Update(w.status())
	case "the exit node is turned off":
		w.exit = ""
		page.Update(w.status())
	case "the user searches for usa", "the user searches for 301", "the user searches for zzz":
		page.SearchEntry.SetText(op[strings.LastIndexByte(op, ' ')+1:])
	case "the user clears the search":
		page.SearchEntry.SetText("")
	case "the app reveals n2":
		if !w.present["n2"] {
			return
		}
		w.revealed = "n2"
		page.Reveal("n2")
		wait = expanderRevealDelay + 200*time.Millisecond
	}
	fvMullvadPump(wait)
	w.check(trace)
}

// fvRowTitle returns an AdwPreferencesRow's title and, for an action
// row, its subtitle.
func fvRowTitle(row *gtk.ListBoxRow) (title, subtitle string) {
	if r, ok := gutil.Cast[adw.ActionRow](row, adw.ActionRowGLibType()); ok {
		return r.GetTitle(), r.GetSubtitle()
	}
	if r, ok := gutil.Cast[adw.ExpanderRow](row, adw.ExpanderRowGLibType()); ok {
		return r.GetTitle(), r.GetSubtitle()
	}
	return "", ""
}

// fvRows lists lb's rows in order, with whether each is shown.
func fvRows(lb *gtk.ListBox, f func(row *gtk.ListBoxRow, shown bool)) {
	for i := int32(0); ; i++ {
		row := lb.GetRowAtIndex(i)
		if row == nil {
			return
		}
		f(row, row.GetChildVisible())
		row.Unref()
	}
}

func (w *fvMullvadWorld) check(trace string) {
	p, page := w.props, w.page
	// A node edited in place is checked under the known findings'
	// names, so that the main properties keep catching other breaks.
	edited := slices.Collect(maps.Keys(w.edited))
	slices.Sort(edited)
	name := func(prop string) string {
		if len(edited) == 0 {
			return prop
		}
		if prop == "GroupedByCountry" {
			return "EditedNodeRegrouped"
		}
		return "EditedNodeResearched"
	}
	if len(edited) > 0 {
		trace += fmt.Sprintf("\n(edited in place: %v)", edited)
	}
	query := strings.Fields(page.SearchEntry.GetText())
	searching := len(query) > 0

	type want struct {
		node  fvMullvadNode
		score int
	}
	var present []fvMullvadNode
	for id, n := range w.nodes {
		if w.present[id] {
			present = append(present, n)
		}
	}
	var matches []want
	for _, n := range present {
		score, ok := peersearch.ScoreFields(mullvadSearchFields(n.view()), query)
		if ok {
			matches = append(matches, want{n, score})
		}
	}
	empty := searching && len(matches) == 0
	p.check(name("EmptyOnlyWithoutMatches"), page.EmptyLabel.GetVisible() == empty && page.LocationList.GetVisible() == !empty,
		"empty label shown = %v, list shown = %v, want empty = %v for %q\n%v", page.EmptyLabel.GetVisible(), page.LocationList.GetVisible(), empty, query, trace)

	// What the list shows at the top level.
	var top []string
	fvRows(page.LocationList, func(row *gtk.ListBoxRow, shown bool) {
		if !shown {
			return
		}
		title, sub := fvRowTitle(row)
		top = append(top, row.GetName()+"|"+title+"|"+sub)
	})
	exitCode := ""
	if w.exit != "" && w.present[w.exit] {
		exitCode = w.nodes[w.exit].code
	}
	if searching && !empty {
		slices.SortFunc(matches, func(a, b want) int {
			return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(mullvadLongLocationName(a.node.view().Hostinfo().Location()), mullvadLongLocationName(b.node.view().Hostinfo().Location())), strings.Compare(a.node.id, b.node.id))
		})
		var wantTop []string
		for _, m := range matches {
			wantTop = append(wantTop, m.node.id+"|"+mullvadLongLocationName(m.node.view().Hostinfo().Location())+"|"+m.node.host)
		}
		p.check(name("SearchListsMatches"), slices.Equal(top, wantTop), "search %q shows %v, want %v\n%v", query, top, wantTop, trace)
	}
	if !searching {
		countries := map[string][]fvMullvadNode{}
		for _, n := range present {
			countries[n.code] = append(countries[n.code], n)
		}
		var wantTop []string
		for code, ns := range countries {
			sub := ""
			if code == exitCode {
				sub = "Current exit node location"
			}
			wantTop = append(wantTop, code+"|"+mullvadLocationName(ns[0].view().Hostinfo().Location())+"|"+sub)
		}
		slices.SortFunc(wantTop, func(a, b string) int { return strings.Compare(strings.Split(a, "|")[1], strings.Split(b, "|")[1]) })
		p.check(name("GroupedByCountry"), slices.Equal(top, wantTop), "grouped list shows %v, want %v\n%v", top, wantTop, trace)

		// Each country's rows.
		fvRows(page.LocationList, func(row *gtk.ListBoxRow, shown bool) {
			er, ok := gutil.Cast[adw.ExpanderRow](row, adw.ExpanderRowGLibType())
			if !ok || !shown {
				return
			}
			var got []string
			fvRows(gutil.ExpanderRowListBox(er), func(r *gtk.ListBoxRow, _ bool) {
				title, sub := fvRowTitle(r)
				got = append(got, r.GetName()+"|"+title+"|"+sub)
			})
			ns := countries[row.GetName()]
			wantRows, ordered := fvLiteralCityRows(ns)
			if !ordered {
				for _, n := range ns {
					wantRows = append(wantRows, n.id+"|"+n.city+"|"+n.host)
				}
				slices.Sort(wantRows)
			}
			gotRows := got
			if !ordered {
				gotRows = slices.Clone(got)
				slices.Sort(gotRows)
			}
			p.check(name("GroupedByCountry"), slices.Equal(gotRows, wantRows), "%v lists %v, want %v\n%v", row.GetName(), gotRows, wantRows, trace)
		})
	}

	title, attention := "Mullvad Exit Nodes", false
	if exitCode != "" {
		title, attention = mullvadLongLocationName(w.nodes[w.exit].view().Hostinfo().Location()), true
	}
	vp := page.stackPage
	p.check("StackPageFollowsExitNode", vp.GetTitle() == title && vp.GetNeedsAttention() == attention,
		"sidebar shows %q, attention %v, want %q, %v\n%v", vp.GetTitle(), vp.GetNeedsAttention(), title, attention, trace)

	if w.revealed != "" {
		focus := w.win.GetFocus()
		var focused string
		if focus != nil {
			focused = focus.GetName()
			focus.Unref()
		}
		node := page.exitNodes[tailcfg.StableNodeID(w.revealed)]
		expanded := node != nil && (node.flat || page.locations[node.country].GetExpanded())
		p.check("RevealShowsNode", page.SearchEntry.GetText() == "" && expanded && focused == w.revealed,
			"after Reveal(%v): search %q, expanded %v, focus on %q\n%v", w.revealed, page.SearchEntry.GetText(), expanded, focused, trace)
	}
}

func (w *fvMullvadWorld) fingerprint() string {
	var ids []string
	for id, n := range w.nodes {
		if w.present[id] {
			ids = append(ids, n.host+"@"+n.code)
		}
	}
	slices.Sort(ids)
	expanded := ""
	for code, loc := range w.page.locations {
		if loc.GetExpanded() {
			expanded += code
		}
	}
	return fmt.Sprintf("%v exit=%v query=%q expanded=%v edited=%v", ids, w.exit, w.page.SearchEntry.GetText(), expanded, len(w.edited) > 0)
}

func (w *fvMullvadWorld) done() {
	w.win.SetChild(nil)
	w.win.Destroy()
	w.stack.Remove(w.page.Widget())
	w.page.Widget().Unref()
	w.stack.Unref()
	fvMullvadPump(0)
}

func TestFVMullvadPage(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 4
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	props := fvNewProps(t, []string{"GroupedByCountry", "SearchListsMatches", "EmptyOnlyWithoutMatches", "StackPageFollowsExitNode", "RevealShowsNode", "EditedNodeRegrouped", "EditedNodeResearched"}, fvMullvadKnown...)
	fvExplore(t, depth, fvMullvadOps,
		func() *fvMullvadWorld {
			w := &fvMullvadWorld{
				props:   props,
				present: map[string]bool{"n1": true, "n2": true, "n3": true},
				nodes:   map[string]fvMullvadNode{"n1": fvNYC, "n2": fvCHI, "n3": fvBER},
				edited:  map[string]bool{},
			}
			s := w.status()
			w.stack = adw.NewViewStack()
			w.page = NewMullvadPage(&App{}, s)
			// Typing reaches setQuery at once rather than after
			// GtkSearchEntry's 150ms delay, which the page doesn't
			// depend on.
			w.page.SearchEntry.SetSearchDelay(0)
			vp := w.stack.AddNamed(w.page.Widget(), "mullvad")
			w.page.Bind(vp)
			vp.Unref()
			w.page.Update(s)
			w.win = gtk.NewWindow()
			w.win.SetChild(&w.stack.Widget)
			w.win.Present()
			fvMullvadPump(0)
			return w
		},
		func(w *fvMullvadWorld, op string, seq []string) { w.step(op, seq) },
		(*fvMullvadWorld).fingerprint, (*fvMullvadWorld).done)
	props.report()
}

// fvMullvadKnown are the findings in SKILL.md.
var fvMullvadKnown = []string{"EditedNodeRegrouped", "EditedNodeResearched"}
