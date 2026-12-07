package ui

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/util/set"
)

func TestSidebarLayout(t *testing.T) {
	online := layoutPeer(t, "online", "alpha", true, false, false)
	online2 := layoutPeer(t, "online2", "bravo", true, false, false)
	exit := layoutPeer(t, "exit", "gateway", true, true, false)
	offlinePeer := layoutPeer(t, "offline-peer", "zeta", false, false, false)
	offlineExit := layoutPeer(t, "offline-exit", "old-gw", false, true, false)
	sharee := layoutPeer(t, "sharee", "shared", true, false, true)
	workstation := layoutPeer(t, "workstation", "workstation", true, false, false)
	server := layoutPeer(t, "server", "server", true, false, false)
	srvBackup := layoutPeer(t, "srv-backup", "srv-backup", true, false, false)

	peers := []tailcfg.NodeView{online, online2, exit, offlinePeer, offlineExit, sharee, workstation, server, srvBackup}
	running := layoutStatus(peers)
	stopped := layoutStatus(peers)
	stopped.State = ipn.Stopped

	pages := []string{"self", "mullvad", "offline", "online", "online2", "exit", "offline-peer", "offline-exit", "sharee", "workstation", "server", "srv-backup"}

	tests := []struct {
		name        string
		pages       []string
		status      *tsutil.IPNStatus
		showOffline bool
		query       string
		want        []sidebarPage
	}{
		{
			name:   "offline daemon",
			pages:  pages,
			status: stopped,
			want:   []sidebarPage{{name: "offline"}},
		},
		{
			name:        "sections",
			pages:       pages,
			status:      running,
			showOffline: true,
			want: []sidebarPage{
				{name: "self", section: "This machine"},
				{name: "mullvad", section: "Exit Nodes"},
				{name: "exit"},
				{name: "offline-exit"},
				{name: "online", section: "Online"},
				{name: "online2"},
				{name: "server"},
				{name: "srv-backup"},
				{name: "workstation"},
				{name: "offline-peer", section: "Offline"},
			},
		},
		{
			name:        "hide offline",
			pages:       pages,
			status:      running,
			showOffline: false,
			want: []sidebarPage{
				{name: "self", section: "This machine"},
				{name: "mullvad", section: "Exit Nodes"},
				{name: "exit"},
				{name: "offline-exit"},
				{name: "online", section: "Online"},
				{name: "online2"},
				{name: "server"},
				{name: "srv-backup"},
				{name: "workstation"},
			},
		},
		{
			name:        "no mullvad",
			pages:       []string{"self", "exit", "online"},
			status:      running,
			showOffline: true,
			want: []sidebarPage{
				{name: "self", section: "This machine"},
				{name: "exit", section: "Exit Nodes"},
				{name: "online", section: "Online"},
			},
		},
		{
			name:        "search ranked no sections",
			pages:       pages,
			status:      running,
			showOffline: true,
			query:       "srv",
			want: []sidebarPage{
				{name: "srv-backup"},
				{name: "server"},
			},
		},
		{
			name:        "search omits self mullvad offline",
			pages:       pages,
			status:      running,
			showOffline: true,
			query:       "workstation",
			want: []sidebarPage{
				{name: "workstation"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sidebarLayout(slices.Values(tt.pages), tt.status, tt.showOffline, tt.query)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func layoutStatus(peers []tailcfg.NodeView) *tsutil.IPNStatus {
	s := &tsutil.IPNStatus{
		State: ipn.Running,
		Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView, len(peers)),
	}
	for _, p := range peers {
		s.Peers[p.StableID()] = p
	}
	return s
}

func layoutPeer(t *testing.T, id, hostname string, online, exit, sharee bool) tailcfg.NodeView {
	t.Helper()
	hi := &tailcfg.Hostinfo{Hostname: hostname, ShareeNode: sharee}
	n := &tailcfg.Node{
		ID:       tailcfg.NodeID(len(id)),
		StableID: tailcfg.StableNodeID(id),
		Name:     hostname + ".example.ts.net.",
		Hostinfo: hi.View(),
		Online:   &online,
	}
	if exit {
		n.AllowedIPs = []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()}
	}
	n.InitDisplayNames("example.ts.net")
	return n.View()
}

// TestPeerUpdatesDontRebuildSidebar checks that the stack's pages don't
// change while the sidebar is attached during peer updates. The sidebar
// rebuilds all of its rows for each change, which made the window take
// seconds to open on a tailnet with a couple hundred peers.
func TestPeerUpdatesDontRebuildSidebar(t *testing.T) {
	requireGTK(t)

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
	defer win.Dispose()

	attached := func() bool {
		stack := win.PeersSidebar.GetStack()
		if stack == nil {
			return false
		}
		defer stack.Unref()
		return stack.GoPointer() == win.PeersStack.GoPointer()
	}

	var rebuilds int
	itemsChanged := func(_, _, _, _, _ uintptr) {
		if attached() {
			rebuilds++
		}
	}
	sectionsChanged := func(_, _, _, _ uintptr) {
		if attached() {
			rebuilds++
		}
	}
	pages := win.PeersStack.GetPages()
	defer gutil.Obj(pages).Unref()
	gobject.SignalConnect(pages.GoPointer(), "items-changed", glib.NewCallback(&itemsChanged))
	gobject.SignalConnect(pages.GoPointer(), "sections-changed", glib.NewCallback(&sectionsChanged))

	update := func(name string, peers []tailcfg.NodeView) {
		t.Helper()
		status := layoutStatus(peers)
		status.Prefs = ipn.NewPrefs().View()
		rebuilds = 0
		win.updatePeers(status)
		if rebuilds != 0 {
			t.Errorf("%s: sidebar rebuilt %d times during the update", name, rebuilds)
		}
		if !attached() {
			t.Fatalf("%s: sidebar left detached from the stack", name)
		}
		want := sidebarNames(sidebarLayout(maps.Keys(win.pages), status, win.showOffline, win.peerQuery))
		if got := win.stackPageNames(); !slices.Equal(got, want) {
			t.Errorf("%s: stack pages = %v, want %v", name, got, want)
		}
	}

	peers := make([]tailcfg.NodeView, 200)
	for i := range peers {
		peers[i] = layoutPeer(t, fmt.Sprintf("peer-%03d", i), fmt.Sprintf("peer-%03d", i), true, false, false)
	}
	update("initial", peers)

	peers[0] = layoutPeer(t, "peer-000", "peer-000", false, false, false)
	update("peer offline", peers)

	update("peers removed", peers[100:])
}

// TestRestackPreservesChromeAndSections checks that incremental restack
// keeps stackOrder aligned with GTK, restores stack-page chrome via Bind
// across search and hide-offline toggles, and updates section headers.
func TestRestackPreservesChromeAndSections(t *testing.T) {
	requireGTK(t)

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

	exit := layoutPeer(t, "exit", "gateway", true, true, false)
	alpha := layoutPeer(t, "alpha", "alpha", true, false, false)
	bravo := layoutPeer(t, "bravo", "bravo", true, false, false)
	charlie := layoutPeer(t, "charlie", "charlie", false, false, false)

	status := layoutStatus([]tailcfg.NodeView{exit, alpha, bravo, charlie})
	status.Prefs = (&ipn.Prefs{ExitNodeID: "exit"}).View()
	win.updatePeers(status)

	checkSections := func(step string, want map[string]string) {
		t.Helper()
		if got := win.stackPageNames(); !slices.Equal(got, win.stackOrder) {
			t.Fatalf("%s: stackOrder = %v, GTK stack = %v", step, win.stackOrder, got)
		}
		for _, vp := range win.viewStackPages() {
			wantSec := want[vp.name]
			if gotSec := vp.page.GetSectionTitle(); gotSec != wantSec {
				t.Errorf("%s: page %q section title = %q, want %q", step, vp.name, gotSec, wantSec)
			}
			if gotStarts := vp.page.GetStartsSection(); gotStarts != (wantSec != "") {
				t.Errorf("%s: page %q starts-section = %v, want %v", step, vp.name, gotStarts, wantSec != "")
			}
		}
	}

	checkSections("initial", map[string]string{
		"exit":    "Exit Nodes",
		"alpha":   "Online",
		"charlie": "Offline",
	})

	// Hide offline peers: prefix stays untouched, offline section gone.
	win.SetShowOffline(false)
	checkSections("hide offline", map[string]string{
		"exit":  "Exit Nodes",
		"alpha": "Online",
	})

	// Search filters to bravo (no sections), then clear search restores sections and chrome.
	win.setPeerQuery("bravo")
	checkSections("search", map[string]string{})
	if got := win.stackPages["bravo"].GetTitle(); got != "bravo" {
		t.Errorf("search bravo title = %q, want %q", got, "bravo")
	}

	win.setPeerQuery("")
	win.SetShowOffline(true)
	checkSections("restored", map[string]string{
		"exit":    "Exit Nodes",
		"alpha":   "Online",
		"charlie": "Offline",
	})
	if got := win.stackPages["exit"].GetTitle(); got != "gateway" {
		t.Errorf("restored exit title = %q, want %q", got, "gateway")
	}
	if !win.stackPages["exit"].GetNeedsAttention() {
		t.Error("restored exit page lost needs-attention")
	}
	if got := win.stackPages["exit"].GetIconName(); got == "" {
		t.Error("restored exit page lost icon name")
	}

	// Alpha goes offline: bravo now starts Online, alpha now starts Offline.
	alphaOff := layoutPeer(t, "alpha", "alpha", false, false, false)
	status2 := layoutStatus([]tailcfg.NodeView{exit, alphaOff, bravo, charlie})
	status2.Prefs = status.Prefs
	win.updatePeers(status2)
	checkSections("alpha offline", map[string]string{
		"exit":  "Exit Nodes",
		"bravo": "Online",
		"alpha": "Offline",
	})
}

// TestPeerPageCachedUpdates checks that PeerPage updates every widget
// when peer fields or engine stats change and reconciles ExitNodeRow
// after a user toggle even when the next status keeps the same state.
func TestPeerPageCachedUpdates(t *testing.T) {
	requireGTK(t)

	k := key.NewNode().Public()
	mkPeer := func(hostname string, online, exitOpt bool, lastSeen time.Time, addr, route string) tailcfg.NodeView {
		hi := &tailcfg.Hostinfo{Hostname: hostname}
		n := &tailcfg.Node{
			ID:        1,
			StableID:  "p1",
			Name:      hostname + ".example.ts.net.",
			Key:       k,
			Hostinfo:  hi.View(),
			Online:    &online,
			Addresses: []netip.Prefix{netip.MustParsePrefix(addr)},
			Created:   time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		}
		if !lastSeen.IsZero() {
			n.LastSeen = &lastSeen
		}
		if exitOpt {
			n.AllowedIPs = []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()}
		}
		if route != "" {
			n.PrimaryRoutes = []netip.Prefix{netip.MustParsePrefix(route)}
		}
		n.InitDisplayNames("example.ts.net")
		return n.View()
	}

	stack := adw.NewViewStack()
	defer stack.Unref()

	p1 := mkPeer("alpha", true, true, time.Time{}, "100.64.0.1/32", "10.0.0.0/24")
	s1 := layoutStatus([]tailcfg.NodeView{p1})
	s1.Prefs = ipn.NewPrefs().View()
	s1.FileTargets = set.Of[tailcfg.StableNodeID]("p1")

	page := NewPeerPage(&App{}, s1, p1)
	vp := stack.AddNamed(page.Widget(), "p1")
	page.Bind(vp)
	defer func() {
		stack.Remove(page.Widget())
		vp.Unref()
		page.Widget().Unref()
	}()

	page.Update(s1)
	if page.Page.GetTitle() != "alpha" || page.Page.GetDescription() != "alpha.example.ts.net." {
		t.Fatalf("initial identity = (%q, %q)", page.Page.GetTitle(), page.Page.GetDescription())
	}
	if !page.sendFileAction.GetEnabled() {
		t.Fatal("sendFileAction not enabled")
	}
	if page.LastSeenRow.GetVisible() {
		t.Fatal("LastSeenRow visible for online peer")
	}
	if !page.ExitNodeRow.GetVisible() || page.exitSwitch.sw.GetState() {
		t.Fatal("ExitNodeRow state wrong initially")
	}

	// Same peer pointer, exit node turned on, file target removed.
	s2 := layoutStatus([]tailcfg.NodeView{p1})
	s2.Prefs = (&ipn.Prefs{ExitNodeID: "p1"}).View()
	page.Update(s2)
	if page.sendFileAction.GetEnabled() {
		t.Fatal("sendFileAction still enabled after target removed")
	}
	if !page.exitSwitch.sw.GetState() || !vp.GetNeedsAttention() {
		t.Fatal("exit node activation did not update switch and stack page")
	}

	// Simulate a user toggling the switch while status stays active:
	// dirty flag ensures the next Update reconciles it back to true.
	page.exitSwitch.synced = false
	page.exitSwitch.sw.SetActive(false)
	page.Update(s2)
	if !page.exitSwitch.sw.GetActive() || !page.exitSwitch.sw.GetState() {
		t.Fatal("toggled switch was not reconciled on unchanged status")
	}

	// New peer NodeView: renamed, offline, new address and route.
	ls := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	p2 := mkPeer("beta", false, false, ls, "100.64.0.2/32", "")
	s3 := layoutStatus([]tailcfg.NodeView{p2})
	s3.Prefs = ipn.NewPrefs().View()
	page.Update(s3)
	if page.Page.GetTitle() != "beta" || vp.GetTitle() != "beta" {
		t.Fatalf("renamed peer = (%q, %q)", page.Page.GetTitle(), vp.GetTitle())
	}
	if !page.LastSeenRow.GetVisible() || page.LastSeen.GetText() != formatTime(ls) {
		t.Fatalf("offline lastSeen = (%v, %q)", page.LastSeenRow.GetVisible(), page.LastSeen.GetText())
	}
	if page.ExitNodeRow.GetVisible() {
		t.Fatal("ExitNodeRow still visible after exit option removed")
	}
	if got := slices.Collect(page.addrModel.All()); !slices.Equal(got, []netip.Addr{netip.MustParseAddr("100.64.0.2")}) {
		t.Fatalf("addrs = %v", got)
	}
	if page.routeModel.Len() != 0 {
		t.Fatalf("routes len = %d, want 0", page.routeModel.Len())
	}

	// Engine updates: initial, partial change, and unchanged.
	hs := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	page.Update(&tsutil.EngineStatus{LivePeers: map[key.NodePublic]ipnstate.PeerStatusLite{
		k: {RxBytes: 123, TxBytes: 456, LastHandshake: hs},
	}})
	if page.RxBytes.GetText() != "123" || page.TxBytes.GetText() != "456" || page.LastHandshake.GetText() != formatTime(hs) {
		t.Fatalf("engine initial = (%q, %q, %q)", page.RxBytes.GetText(), page.TxBytes.GetText(), page.LastHandshake.GetText())
	}
	page.Update(&tsutil.EngineStatus{LivePeers: map[key.NodePublic]ipnstate.PeerStatusLite{
		k: {RxBytes: 999, TxBytes: 456, LastHandshake: hs},
	}})
	if page.RxBytes.GetText() != "999" || page.TxBytes.GetText() != "456" {
		t.Fatalf("engine updated = (%q, %q)", page.RxBytes.GetText(), page.TxBytes.GetText())
	}
}
