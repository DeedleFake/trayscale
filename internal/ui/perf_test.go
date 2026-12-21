package ui

import (
	"fmt"
	"maps"
	"net/netip"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func benchPeer(i int, online, exit bool) tailcfg.NodeView {
	id := fmt.Sprintf("peer-%03d", i)
	hi := &tailcfg.Hostinfo{Hostname: id}
	n := &tailcfg.Node{
		ID:        tailcfg.NodeID(i + 1),
		StableID:  tailcfg.StableNodeID(id),
		Name:      id + ".example.ts.net.",
		Key:       key.NewNode().Public(),
		Hostinfo:  hi.View(),
		Online:    &online,
		Addresses: []netip.Prefix{netip.MustParsePrefix(fmt.Sprintf("100.64.%d.%d/32", i/250+1, i%250+1))},
		Created:   time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if exit {
		n.AllowedIPs = []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()}
	}
	n.InitDisplayNames("example.ts.net")
	return n.View()
}

func newBenchWindow(b *testing.B, nPeers, nMullvad int) (*MainWindow, *tsutil.IPNStatus, []tailcfg.NodeView) {
	b.Helper()
	if !initGTK() {
		b.Skip("no display")
	}

	win := &MainWindow{
		app:          &App{},
		pages:        make(map[string]Page),
		stackPages:   make(map[string]*adw.ViewStackPage),
		showOffline:  true,
		PeersStack:   adw.NewViewStack(),
		PeersSidebar: adw.NewViewSwitcherSidebar(),
	}
	win.PeersSidebar.SetStack(win.PeersStack)
	b.Cleanup(func() {
		win.PeersSidebar.SetStack(nil)
		win.Dispose()
		win.PeersSidebar.Unref()
		win.PeersStack.Unref()
	})

	peers := make([]tailcfg.NodeView, nPeers)
	status := &tsutil.IPNStatus{
		State: ipn.Running,
		Prefs: ipn.NewPrefs().View(),
		Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView, nPeers+nMullvad),
	}
	for i := range nPeers {
		p := benchPeer(i, i%3 != 0, i == 0)
		peers[i] = p
		status.Peers[p.StableID()] = p
	}
	for i := range nMullvad {
		p := mullvadNode(i)
		status.Peers[p.StableID()] = p
	}
	win.updatePeers(status)
	return win, status, peers
}

func BenchmarkMainWindowNoopUpdate(b *testing.B) {
	win, status, _ := newBenchWindow(b, 200, 150)
	b.ResetTimer()
	for b.Loop() {
		win.updatePeers(status)
	}
}

func BenchmarkMainWindowPeerChurn(b *testing.B) {
	win, base, _ := newBenchWindow(b, 200, 150)

	flipOnline := benchPeer(10, true, false)
	flipOffline := benchPeer(10, false, false)

	sOnline := &tsutil.IPNStatus{State: ipn.Running, Prefs: base.Prefs, Peers: maps.Clone(base.Peers)}
	sOnline.Peers[flipOnline.StableID()] = flipOnline
	sOffline := &tsutil.IPNStatus{State: ipn.Running, Prefs: base.Prefs, Peers: maps.Clone(base.Peers)}
	sOffline.Peers[flipOffline.StableID()] = flipOffline

	b.ResetTimer()
	toggle := false
	for b.Loop() {
		toggle = !toggle
		if toggle {
			win.updatePeers(sOffline)
		} else {
			win.updatePeers(sOnline)
		}
	}
}

func BenchmarkMainWindowEngineUpdate(b *testing.B) {
	win, _, peers := newBenchWindow(b, 200, 150)

	live := make(map[key.NodePublic]ipnstate.PeerStatusLite, 2)
	k0 := peers[1].Key()
	k1 := peers[2].Key()
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	live[k0] = ipnstate.PeerStatusLite{RxBytes: 1000, TxBytes: 2000, LastHandshake: ts}
	live[k1] = ipnstate.PeerStatusLite{RxBytes: 3000, TxBytes: 4000, LastHandshake: ts}
	engine := &tsutil.EngineStatus{LivePeers: live}
	win.Update(engine)

	b.ResetTimer()
	var n int64
	for b.Loop() {
		n += 1024
		live[k0] = ipnstate.PeerStatusLite{RxBytes: n, TxBytes: n * 2, LastHandshake: ts}
		live[k1] = ipnstate.PeerStatusLite{RxBytes: n * 3, TxBytes: n * 4, LastHandshake: ts}
		win.Update(engine)
	}
}

func BenchmarkMainWindowPeerSearch(b *testing.B) {
	win, _, _ := newBenchWindow(b, 200, 150)
	queries := []string{"peer-01", "peer-015", "zzz", ""}

	b.ResetTimer()
	for b.Loop() {
		for _, q := range queries {
			win.setPeerQuery(q)
		}
	}
}

func BenchmarkMullvadPageApplySearch(b *testing.B) {
	if !initGTK() {
		b.Skip("no display")
	}

	status := &tsutil.IPNStatus{
		State: ipn.Running,
		Prefs: (&ipn.Prefs{ExitNodeID: "mullvad-42"}).View(),
	}

	stack := adw.NewViewStack()
	defer stack.Unref()
	page := NewMullvadPage(&App{}, status)
	vp := stack.AddNamed(page.Widget(), "mullvad")
	page.Bind(vp)
	vp.Unref()
	defer func() {
		stack.Remove(page.Widget())
		page.Widget().Unref()
	}()

	for i := range 535 {
		page.getExitNodeRow(mullvadNode(i))
	}
	page.applySearch()

	b.ResetTimer()
	for b.Loop() {
		page.applySearch()
	}
}

func benchMullvadPagePeerRefresh(b *testing.B, query string) {
	b.Helper()
	if !initGTK() {
		b.Skip("no display")
	}

	self := (&tailcfg.Node{
		ID:       1,
		StableID: "self",
		CapMap:   tailcfg.NodeCapMap{"mullvad": nil},
	}).View()

	makeStatus := func() *tsutil.IPNStatus {
		s := &tsutil.IPNStatus{
			State: ipn.Running,
			Prefs: (&ipn.Prefs{ExitNodeID: "mullvad-42"}).View(),
			Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView, 535),
		}
		s.SetSelf(self)
		for i := range 535 {
			p := mullvadNode(i)
			s.Peers[p.StableID()] = p
		}
		return s
	}

	s1 := makeStatus()
	s2 := makeStatus()

	stack := adw.NewViewStack()
	defer stack.Unref()
	page := NewMullvadPage(&App{}, s1)
	vp := stack.AddNamed(page.Widget(), "mullvad")
	page.Bind(vp)
	vp.Unref()
	defer func() {
		stack.Remove(page.Widget())
		page.Widget().Unref()
	}()

	if !page.Update(s1) || len(page.exitNodes) != 535 {
		b.Fatalf("expected 535 exit nodes, got %d", len(page.exitNodes))
	}
	if query != "" {
		page.setQuery(query)
	}

	b.ResetTimer()
	toggle := false
	for b.Loop() {
		toggle = !toggle
		if toggle {
			page.Update(s2)
		} else {
			page.Update(s1)
		}
	}
}

func BenchmarkMullvadPagePeerRefreshIdle(b *testing.B) {
	benchMullvadPagePeerRefresh(b, "")
}

func BenchmarkMullvadPagePeerRefreshSearching(b *testing.B) {
	benchMullvadPagePeerRefresh(b, "city 1")
}

func BenchmarkSplitCityState(b *testing.B) {
	cities := []string{
		"Ashburn, VA",
		"New York, NY",
		"Washington, DC",
		"Los Angeles, CA",
		"Stockholm",
		"Frankfurt",
		"Tokyo",
		"London",
	}
	for b.Loop() {
		for _, c := range cities {
			_, _ = splitCityState(c)
		}
	}
}
