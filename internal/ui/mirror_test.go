package ui

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

// mirrorRuns returns how many generated sequences a mirror test runs.
// TRAYSCALE_MIRROR_RUNS raises it for a deeper search; the
// verify-ui-mirrors skill sets it.
func mirrorRuns(t *testing.T, def int) int {
	t.Helper()
	s := os.Getenv("TRAYSCALE_MIRROR_RUNS")
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		t.Fatalf("TRAYSCALE_MIRROR_RUNS=%q is not a positive integer", s)
	}
	return n
}

// mirrorPeer is one generated peer's fields.
type mirrorPeer struct {
	present, online, exitOpt bool
	name                     int
}

var mirrorHostnames = []string{"alpha", "bravo", "alpha", "zulu"}

// mirrorTailnet generates IPN statuses, reusing a peer's NodeView until
// one of its fields changes, as tailscaled's bus does.
type mirrorTailnet struct {
	peers   []mirrorPeer
	views   []tailcfg.NodeView
	exit    int // index of the exit node, or -1
	stopped bool
}

func (n *mirrorTailnet) view(i int) tailcfg.NodeView {
	if n.views[i].Valid() {
		return n.views[i]
	}
	p := n.peers[i]
	id := "p" + strconv.Itoa(i)
	online := p.online
	hostname := mirrorHostnames[p.name]
	hi := &tailcfg.Hostinfo{Hostname: hostname}
	node := &tailcfg.Node{
		ID:        tailcfg.NodeID(i + 1),
		StableID:  tailcfg.StableNodeID(id),
		Name:      hostname + "-" + id + ".example.ts.net.",
		Hostinfo:  hi.View(),
		Online:    &online,
		Addresses: []netip.Prefix{netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, byte(i + 1)}), 32)},
	}
	if p.exitOpt {
		node.AllowedIPs = []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()}
	}
	node.InitDisplayNames("example.ts.net")
	n.views[i] = node.View()
	return n.views[i]
}

func (n *mirrorTailnet) status() *tsutil.IPNStatus {
	s := &tsutil.IPNStatus{State: ipn.Running, Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView)}
	if n.stopped {
		s.State = ipn.Stopped
	}
	prefs := &ipn.Prefs{WantRunning: !n.stopped}
	for i, p := range n.peers {
		if !p.present {
			continue
		}
		v := n.view(i)
		s.Peers[v.StableID()] = v
		if i == n.exit {
			prefs.ExitNodeID = v.StableID()
		}
	}
	s.Prefs = prefs.View()
	return s
}

// step changes one thing about the tailnet or the window and returns
// what it did.
func (n *mirrorTailnet) step(r *rand.Rand, win *MainWindow) string {
	i := r.IntN(len(n.peers))
	p := &n.peers[i]
	switch r.IntN(10) {
	case 0, 1:
		p.present = !p.present
		n.views[i] = tailcfg.NodeView{}
		return fmt.Sprintf("p%d present=%v", i, p.present)
	case 2, 3:
		p.online = !p.online
		n.views[i] = tailcfg.NodeView{}
		return fmt.Sprintf("p%d online=%v", i, p.online)
	case 4:
		p.exitOpt = !p.exitOpt
		n.views[i] = tailcfg.NodeView{}
		return fmt.Sprintf("p%d exitOpt=%v", i, p.exitOpt)
	case 5:
		p.name = r.IntN(len(mirrorHostnames))
		n.views[i] = tailcfg.NodeView{}
		return fmt.Sprintf("p%d name=%s", i, mirrorHostnames[p.name])
	case 6:
		n.exit = r.IntN(len(n.peers)+1) - 1
		return fmt.Sprintf("exit node p%d", n.exit)
	case 7:
		show := !win.showOffline
		win.SetShowOffline(show)
		return fmt.Sprintf("show offline=%v", show)
	case 8:
		q := []string{"", "", "alpha", "p1", "zz", "bravo"}[r.IntN(6)]
		win.setPeerQuery(q)
		return fmt.Sprintf("query %q", q)
	default:
		if r.IntN(3) == 0 {
			n.stopped = !n.stopped
			return fmt.Sprintf("stopped=%v", n.stopped)
		}
		return "status unchanged"
	}
}

// TestSidebarMirror checks MainWindow's Go mirrors of PeersStack over
// generated sequences of peer changes, exit node changes, hide-offline
// and search toggles, and stop and start. After every step, stackOrder
// must be the stack's pages, those must be the sidebar layout's pages,
// each page's section header and stackSections entry must be the
// layout's, stackPages must hold each page's ViewStackPage, and each
// peer page's stack-page chrome and cached widgets must show its peer.
func TestSidebarMirror(t *testing.T) {
	requireGTK(t)

	runs := mirrorRuns(t, 15)
	for seed := range uint64(runs) {
		runSidebarMirror(t, seed)
	}
}

func runSidebarMirror(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 0x73696465626172))
	win := &MainWindow{
		app:          &App{},
		pages:        make(map[string]Page),
		stackPages:   make(map[string]*adw.ViewStackPage),
		showOffline:  true,
		PeersStack:   adw.NewViewStack(),
		PeersSidebar: adw.NewViewSwitcherSidebar(),
	}
	win.profileModel = gtk.NewStringList(nil)
	win.profileModel.Ref()
	win.profileSortModel = gtk.NewSortListModel(win.profileModel, &newStringSorter().Sorter)
	win.PeersSidebar.SetStack(win.PeersStack)
	defer func() {
		win.PeersSidebar.SetStack(nil)
		win.Dispose()
		win.PeersSidebar.Unref()
		win.PeersStack.Unref()
	}()

	n := &mirrorTailnet{peers: make([]mirrorPeer, 6), views: make([]tailcfg.NodeView, 6), exit: -1}
	for i := range n.peers {
		n.peers[i] = mirrorPeer{present: r.IntN(3) > 0, online: r.IntN(2) == 0, exitOpt: r.IntN(3) == 0, name: r.IntN(len(mirrorHostnames))}
	}

	var steps []string
	status := n.status()
	win.updatePeers(status)
	steps = append(steps, "initial")
	for range 40 {
		steps = append(steps, n.step(r, win))
		if s := n.status(); s.State != status.State || !maps.Equal(s.Peers, status.Peers) || s.Prefs.ExitNodeID() != status.Prefs.ExitNodeID() || strings.HasPrefix(steps[len(steps)-1], "status") {
			status = s
			win.updatePeers(status)
		}
		checkSidebarMirror(t, win, status, seed, steps)
	}
}

func checkSidebarMirror(t *testing.T, win *MainWindow, status *tsutil.IPNStatus, seed uint64, steps []string) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("seed %d, steps %q: %s", seed, steps, fmt.Sprintf(format, args...))
	}

	if win.sidebarHold != 0 {
		fail("sidebarHold = %d after the step", win.sidebarHold)
	}
	if stack := win.PeersSidebar.GetStack(); stack == nil {
		fail("sidebar left detached")
	} else {
		attached := stack.GoPointer() == win.PeersStack.GoPointer()
		stack.Unref()
		if !attached {
			fail("sidebar attached to another stack")
		}
	}

	vps := win.viewStackPages()
	names := make([]string, len(vps))
	for i, vp := range vps {
		names[i] = vp.name
	}
	if !slices.Equal(names, win.stackOrder) {
		fail("stackOrder = %v, GTK stack = %v", win.stackOrder, names)
	}
	layout := sidebarLayout(maps.Keys(win.pages), status, win.showOffline, win.peerQuery)
	if want := sidebarNames(layout); !slices.Equal(names, want) {
		fail("GTK stack = %v, layout = %v", names, want)
	}
	if len(names) > 0 && !slices.Contains(names, win.PeersStack.GetVisibleChildName()) {
		fail("visible page %q is not in the stack %v", win.PeersStack.GetVisibleChildName(), names)
	}

	for i, vp := range vps {
		want := layout[i].section
		if got := vp.page.GetSectionTitle(); got != want {
			fail("page %q section title = %q, want %q", vp.name, got, want)
		}
		if got := vp.page.GetStartsSection(); got != (want != "") {
			fail("page %q starts-section = %v, want %v", vp.name, got, want != "")
		}
		if got := win.stackSections[vp.name]; got != want {
			fail("stackSections[%q] = %q, GTK has %q", vp.name, got, want)
		}
		if mine := win.stackPages[vp.name]; mine == nil || mine.GoPointer() != vp.page.GoPointer() {
			fail("stackPages[%q] is not the page in the stack", vp.name)
		}

		page, ok := win.pages[vp.name].(*PeerPage)
		if !ok {
			continue
		}
		peer := status.Peers[tailcfg.StableNodeID(vp.name)]
		online := peerIsOnline(peer)
		exitOpt := peerIsExitNodeOption(peer)
		exitNode := status.Prefs.ExitNodeID() == peer.StableID()
		if got, want := vp.page.GetTitle(), peerName(peer); got != want {
			fail("page %q stack title = %q, want %q", vp.name, got, want)
		}
		if got := vp.page.GetNeedsAttention(); got != exitNode {
			fail("page %q needs-attention = %v, want %v", vp.name, got, exitNode)
		}
		if page.iconNames != peerIconNames(online, exitOpt, exitNode) {
			fail("page %q icon names %v, want %v", vp.name, *page.iconNames, *peerIconNames(online, exitOpt, exitNode))
		}
		if got := vp.page.GetIconName(); got == "" || got != page.iconName {
			fail("page %q stack icon = %q, page chose %q", vp.name, got, page.iconName)
		}
		if got, want := page.Page.GetTitle(), peer.Hostinfo().Hostname(); got != want {
			fail("page %q title = %q, want %q", vp.name, got, want)
		}
		if got := page.ExitNodeRow.GetVisible(); got != exitOpt {
			fail("page %q exit node row visible = %v, want %v", vp.name, got, exitOpt)
		}
		if sw := page.exitSwitch.sw; sw.GetState() != exitNode || sw.GetActive() != exitNode {
			fail("page %q exit switch state %v active %v, want %v", vp.name, sw.GetState(), sw.GetActive(), exitNode)
		}
		if got := page.LastSeenRow.GetVisible(); got != !online {
			fail("page %q last seen row visible = %v, want %v", vp.name, got, !online)
		}
	}
}
