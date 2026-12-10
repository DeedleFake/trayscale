package ui

// Explores every sequence of tailnet changes up to the bound against the
// real SelfPage and PeerPage, each bound to a ViewStack as
// MainWindow.addPage binds it, and updated as MainWindow passes on each
// status. After each step it builds a fresh page from the same statuses
// the way MainWindow builds a new one, and compares every widget each
// page shows, and its stack page, with the fresh one. A difference is a
// cache in SelfPage.UpdateIPN, updateExitNodeRow, PeerPage.updateIPN,
// updateEngine, or Bind that kept a stale value. Run by
// .agents/skills/verify-page-caches/scripts/check-page-caches.

import (
	"fmt"
	"net/netip"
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
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// fvTailnet is the state the statuses are built from. A NodeView or
// PrefsView is rebuilt only when its data changes, as tailscaled's
// notifications and Bus keep unchanged ones, unless a step resends it.
type fvTailnet struct {
	// The peer whose page is checked.
	online, exitOpt, fileTarget, route bool
	host                               string
	lastSeen                           int
	// The self node and prefs.
	selfHost                  string
	advExit, lan, routes, dns bool
	advRoute                  bool
	exit                      string // "", "p", "m", "ip", "auto", "gone"
	files                     int
	rx                        int64

	peer, mullvad, self tailcfg.NodeView
	prefs               ipn.PrefsView
}

var fvPeerKey = key.NewNode().Public()

func (n *fvTailnet) peerView() tailcfg.NodeView {
	if !n.peer.Valid() {
		online := n.online
		node := &tailcfg.Node{
			ID: 2, StableID: "p", Key: fvPeerKey,
			Name:      n.host + ".example.ts.net.",
			Hostinfo:  (&tailcfg.Hostinfo{Hostname: n.host}).View(),
			Online:    &online,
			Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.2/32")},
			Created:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		if !n.online {
			seen := time.Date(2026, 1, 2, n.lastSeen, 0, 0, 0, time.UTC)
			node.LastSeen = &seen
		}
		if n.exitOpt {
			node.AllowedIPs = append(node.AllowedIPs, tsaddr.AllIPv4(), tsaddr.AllIPv6())
		}
		if n.route {
			node.PrimaryRoutes = []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
		}
		node.InitDisplayNames("example.ts.net")
		n.peer = node.View()
	}
	return n.peer
}

func (n *fvTailnet) selfView() tailcfg.NodeView {
	if !n.self.Valid() {
		node := &tailcfg.Node{
			ID: 1, StableID: "self",
			Name:      n.selfHost + ".example.ts.net.",
			Hostinfo:  (&tailcfg.Hostinfo{Hostname: n.selfHost}).View(),
			Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.1/32")},
		}
		node.InitDisplayNames("example.ts.net")
		n.self = node.View()
	}
	return n.self
}

func (n *fvTailnet) mullvadView() tailcfg.NodeView {
	if !n.mullvad.Valid() {
		loc := &tailcfg.Location{Country: "Sweden", CountryCode: "SE", City: "Stockholm"}
		node := &tailcfg.Node{
			ID: 3, StableID: "m", Name: "se-sto-wg-001.mullvad.ts.net.",
			Hostinfo: (&tailcfg.Hostinfo{Hostname: "se-sto-wg-001", Location: loc}).View(),
			Tags:     []string{"tag:mullvad-exit-node"},
		}
		n.mullvad = node.View()
	}
	return n.mullvad
}

func (n *fvTailnet) prefsView() ipn.PrefsView {
	if !n.prefs.Valid() {
		p := &ipn.Prefs{
			WantRunning: true, AdvertiseRoutes: nil,
			ExitNodeAllowLANAccess: n.lan, RouteAll: n.routes, CorpDNS: n.dns,
		}
		if n.advExit {
			p.AdvertiseRoutes = append(p.AdvertiseRoutes, tsaddr.AllIPv4(), tsaddr.AllIPv6())
		}
		if n.advRoute {
			p.AdvertiseRoutes = append(p.AdvertiseRoutes, netip.MustParsePrefix("10.0.0.0/24"))
		}
		switch n.exit {
		case "p":
			p.ExitNodeID = "p"
		case "m":
			p.ExitNodeID = "m"
		case "ip":
			p.ExitNodeIP = netip.MustParseAddr("100.64.0.9")
		case "auto":
			p.AutoExitNode = ipn.AnyExitNode
		case "gone":
			p.ExitNodeID = "gone"
		}
		n.prefs = p.View()
	}
	return n.prefs
}

func (n *fvTailnet) status() *tsutil.IPNStatus {
	s := &tsutil.IPNStatus{
		State:       ipn.Running,
		Prefs:       n.prefsView(),
		Peers:       map[tailcfg.StableNodeID]tailcfg.NodeView{"p": n.peerView(), "m": n.mullvadView()},
		FileTargets: map[tailcfg.StableNodeID]struct{}{},
	}
	if n.fileTarget {
		s.FileTargets["p"] = struct{}{}
	}
	tsutil.FVPagesSetSelf(s, n.selfView())
	return s
}

func (n *fvTailnet) engine() *tsutil.EngineStatus {
	return &tsutil.EngineStatus{LivePeers: map[key.NodePublic]ipnstate.PeerStatusLite{
		fvPeerKey: {RxBytes: n.rx, TxBytes: 2 * n.rx},
	}}
}

func (n *fvTailnet) fileStatus() *tsutil.FileStatus {
	var files []apitype.WaitingFile
	for i := range n.files {
		files = append(files, apitype.WaitingFile{Name: "file" + strconv.Itoa(i), Size: 1})
	}
	return &tsutil.FileStatus{Profile: "A", Files: files}
}

var fvPagesOps = []string{
	"the peer goes offline or online",
	"the peer's hostname changes",
	"the peer's last seen time changes",
	"the peer starts or stops offering to be an exit node",
	"the peer starts or stops taking files",
	"the peer starts or stops routing a subnet",
	"tailscaled resends the peer unchanged",
	"traffic to the peer changes",
	"this machine's hostname changes",
	"tailscaled resends this machine unchanged",
	"advertise exit node is toggled",
	"allow LAN access is toggled",
	"accept routes is toggled",
	"use Tailscale DNS is toggled",
	"this machine starts or stops advertising a subnet",
	"the exit node becomes the peer",
	"the exit node becomes a Mullvad node",
	"the exit node becomes an IP",
	"the exit node becomes automatic",
	"the exit node becomes one not in the netmap",
	"the exit node is turned off",
	"a file arrives",
	"the waiting files are taken",
	"the window restacks the pages",
}

type fvPagesWorld struct {
	props *fvProps
	a     *App
	n     *fvTailnet
	stack *adw.ViewStack
	self  *SelfPage
	peer  *PeerPage
	// The statuses MainWindow has passed on, as it remembers them.
	ipn    *tsutil.IPNStatus
	engine *tsutil.EngineStatus
	files  *tsutil.FileStatus
}

func fvPagesPump() {
	ctx := glib.MainContextDefault()
	for i := 0; i < 3; i++ {
		for ctx.Iteration(false) {
		}
		time.Sleep(time.Millisecond)
	}
}

func (w *fvPagesWorld) step(op string, seq []string) {
	n := w.n
	resetPeer := func() { n.peer = tailcfg.NodeView{} }
	resetSelf := func() { n.self = tailcfg.NodeView{} }
	resetPrefs := func() { n.prefs = ipn.PrefsView{} }
	sendIPN, sendEngine, sendFiles := true, false, false
	switch op {
	case "the peer goes offline or online":
		n.online = !n.online
		resetPeer()
	case "the peer's hostname changes":
		n.host = map[string]string{"bravo": "bravo2", "bravo2": "bravo"}[n.host]
		resetPeer()
	case "the peer's last seen time changes":
		if n.online {
			return
		}
		n.lastSeen++
		resetPeer()
	case "the peer starts or stops offering to be an exit node":
		n.exitOpt = !n.exitOpt
		resetPeer()
	case "the peer starts or stops taking files":
		n.fileTarget = !n.fileTarget
	case "the peer starts or stops routing a subnet":
		n.route = !n.route
		resetPeer()
	case "tailscaled resends the peer unchanged":
		resetPeer()
	case "traffic to the peer changes":
		n.rx += 100
		sendIPN, sendEngine = false, true
	case "this machine's hostname changes":
		n.selfHost = map[string]string{"alpha": "alpha2", "alpha2": "alpha"}[n.selfHost]
		resetSelf()
	case "tailscaled resends this machine unchanged":
		resetSelf()
	case "advertise exit node is toggled":
		n.advExit = !n.advExit
		resetPrefs()
	case "allow LAN access is toggled":
		n.lan = !n.lan
		resetPrefs()
	case "accept routes is toggled":
		n.routes = !n.routes
		resetPrefs()
	case "use Tailscale DNS is toggled":
		n.dns = !n.dns
		resetPrefs()
	case "this machine starts or stops advertising a subnet":
		n.advRoute = !n.advRoute
		resetPrefs()
	case "the exit node becomes the peer", "the exit node becomes a Mullvad node", "the exit node becomes an IP",
		"the exit node becomes automatic", "the exit node becomes one not in the netmap", "the exit node is turned off":
		n.exit = map[string]string{
			"the exit node becomes the peer":              "p",
			"the exit node becomes a Mullvad node":        "m",
			"the exit node becomes an IP":                 "ip",
			"the exit node becomes automatic":             "auto",
			"the exit node becomes one not in the netmap": "gone",
			"the exit node is turned off":                 "",
		}[op]
		resetPrefs()
	case "a file arrives":
		n.files++
		sendIPN, sendFiles = false, true
	case "the waiting files are taken":
		n.files = 0
		sendIPN, sendFiles = false, true
	case "the window restacks the pages":
		// MainWindow.restack removes and re-adds each page, binding
		// it to a new ViewStackPage.
		for name, p := range map[string]interface {
			Widget() *gtk.Widget
			Bind(*adw.ViewStackPage)
		}{"self": w.self, "p": w.peer} {
			w.stack.Remove(p.Widget())
			vp := w.stack.AddNamed(p.Widget(), name)
			p.Bind(vp)
			vp.Unref()
		}
		sendIPN = false
	}
	if sendIPN {
		w.ipn = n.status()
		w.self.Update(w.ipn)
		w.peer.Update(w.ipn)
	}
	if sendEngine {
		w.engine = n.engine()
		w.peer.Update(w.engine)
	}
	if sendFiles {
		w.files = n.fileStatus()
		w.self.Update(w.files)
	}
	fvPagesPump()
	w.check(strings.Join(seq, "\n"))
}

// fvSnapshot lists what every widget under root shows.
func fvSnapshot(root *gtk.Widget) []string {
	var out []string
	var walk func(w *gtk.Widget, depth int)
	walk = func(w *gtk.Widget, depth int) {
		s := fmt.Sprintf("%v%v visible=%v sensitive=%v", strings.Repeat(" ", depth), gutil.TypeName(w), w.GetVisible(), w.GetSensitive())
		if l, ok := gutil.Cast[gtk.Label](w, gtk.LabelGLibType()); ok {
			s += fmt.Sprintf(" label=%q", l.GetLabel())
		}
		if r, ok := gutil.Cast[adw.PreferencesRow](w, adw.PreferencesRowGLibType()); ok {
			s += fmt.Sprintf(" title=%q", r.GetTitle())
		}
		if r, ok := gutil.Cast[adw.ActionRow](w, adw.ActionRowGLibType()); ok {
			s += fmt.Sprintf(" subtitle=%q activatable=%v", r.GetSubtitle(), r.GetActivatable())
		}
		if p, ok := gutil.Cast[adw.StatusPage](w, adw.StatusPageGLibType()); ok {
			s += fmt.Sprintf(" title=%q description=%q", p.GetTitle(), p.GetDescription())
		}
		if sw, ok := gutil.Cast[gtk.Switch](w, gtk.SwitchGLibType()); ok {
			s += fmt.Sprintf(" active=%v state=%v", sw.GetActive(), sw.GetState())
		}
		if img, ok := gutil.Cast[gtk.Image](w, gtk.ImageGLibType()); ok {
			icon := ""
			if g := img.GetGicon(); g != nil {
				icon = g.ToString()
				gutil.Obj(g).Unref()
			}
			s += fmt.Sprintf(" icon=%q gicon=%q", img.GetIconName(), icon)
		}
		out = append(out, s)
		for c := w.GetFirstChild(); c != nil; {
			walk(c, depth+1)
			next := c.GetNextSibling()
			c.Unref()
			c = next
		}
	}
	walk(root, 0)
	return out
}

func fvStackPageView(vp *adw.ViewStackPage) string {
	return fmt.Sprintf("title=%q icon=%q attention=%v badge=%v", vp.GetTitle(), vp.GetIconName(), vp.GetNeedsAttention(), vp.GetBadgeNumber())
}

func fvDiff(got, want []string) string {
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			return fmt.Sprintf("widget %d shows\n  %v\nbut a fresh page shows\n  %v", i, strings.TrimSpace(g), strings.TrimSpace(w))
		}
	}
	return ""
}

func (w *fvPagesWorld) check(trace string) {
	p := w.props
	stack := adw.NewViewStack()
	defer stack.Unref()

	// A fresh self page, as MainWindow.ensureSectionPages adds one and
	// then passes on the latest statuses.
	self := NewSelfPage(w.a, w.ipn)
	vp := stack.AddNamed(self.Widget(), "self")
	self.Bind(vp)
	vp.Unref()
	self.Update(w.ipn)
	if w.files != nil {
		self.Update(w.files)
	}
	// A fresh peer page, as MainWindow.updatePeers adds one.
	peer := NewPeerPage(w.a, w.ipn, w.ipn.Peers["p"])
	vp = stack.AddNamed(peer.Widget(), "p")
	peer.Bind(vp)
	vp.Unref()
	if w.engine != nil {
		peer.Update(w.engine)
	}
	peer.Update(w.ipn)
	fvPagesPump()

	gotSelf, wantSelf := fvSnapshot(w.self.Widget()), fvSnapshot(self.Widget())
	gotSelfVP, wantSelfVP := fvStackPageView(w.stack.GetPage(w.self.Widget())), fvStackPageView(stack.GetPage(self.Widget()))
	p.check("SelfPageMatchesFresh", slices.Equal(gotSelf, wantSelf), "self page: %v\n%v", fvDiff(gotSelf, wantSelf), trace)
	p.check("SelfStackPageMatchesFresh", gotSelfVP == wantSelfVP, "self sidebar entry %v, fresh %v\n%v", gotSelfVP, wantSelfVP, trace)

	gotPeer, wantPeer := fvSnapshot(w.peer.Widget()), fvSnapshot(peer.Widget())
	gotPeerVP, wantPeerVP := fvStackPageView(w.stack.GetPage(w.peer.Widget())), fvStackPageView(stack.GetPage(peer.Widget()))
	gotSend, wantSend := w.peer.sendFileAction.GetEnabled(), peer.sendFileAction.GetEnabled()
	p.check("PeerPageMatchesFresh", slices.Equal(gotPeer, wantPeer) && gotSend == wantSend,
		"peer page: %v (send file enabled %v, fresh %v)\n%v", fvDiff(gotPeer, wantPeer), gotSend, wantSend, trace)
	p.check("PeerStackPageMatchesFresh", gotPeerVP == wantPeerVP, "peer sidebar entry %v, fresh %v\n%v", gotPeerVP, wantPeerVP, trace)

	stack.Remove(self.Widget())
	self.Widget().Unref()
	stack.Remove(peer.Widget())
	peer.Widget().Unref()
}

func (w *fvPagesWorld) fingerprint() string {
	n := *w.n
	n.peer, n.self, n.mullvad, n.prefs = tailcfg.NodeView{}, tailcfg.NodeView{}, tailcfg.NodeView{}, ipn.PrefsView{}
	return fmt.Sprintf("%+v", n)
}

func (w *fvPagesWorld) done() {
	for _, wd := range []*gtk.Widget{w.self.Widget(), w.peer.Widget()} {
		w.stack.Remove(wd)
		wd.Unref()
	}
	w.stack.Unref()
	fvPagesPump()
}

func TestFVPageCaches(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	requireGTK(t)
	depth := 3
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	props := fvNewProps(t, []string{"SelfPageMatchesFresh", "SelfStackPageMatchesFresh", "PeerPageMatchesFresh", "PeerStackPageMatchesFresh"}, fvPagesKnown...)
	fvExplore(t, depth, fvPagesOps,
		func() *fvPagesWorld {
			n := &fvTailnet{online: true, host: "bravo", selfHost: "alpha", dns: true}
			w := &fvPagesWorld{props: props, a: &App{}, n: n, stack: adw.NewViewStack()}
			w.ipn = n.status()
			// MainWindow adds each page, binds it, and then updates
			// it with the status.
			w.self = NewSelfPage(w.a, w.ipn)
			vp := w.stack.AddNamed(w.self.Widget(), "self")
			w.self.Bind(vp)
			vp.Unref()
			w.self.Update(w.ipn)
			w.peer = NewPeerPage(w.a, w.ipn, w.ipn.Peers["p"])
			vp = w.stack.AddNamed(w.peer.Widget(), "p")
			w.peer.Bind(vp)
			vp.Unref()
			w.peer.Update(w.ipn)
			fvPagesPump()
			return w
		},
		func(w *fvPagesWorld, op string, seq []string) { w.step(op, seq) },
		(*fvPagesWorld).fingerprint, (*fvPagesWorld).done)
	props.report()
}

// fvPagesKnown are the findings in SKILL.md.
var fvPagesKnown = []string{}
