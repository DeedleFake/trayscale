package tray

// Explores every sequence of the calls App makes on the tray, up to the
// bound, against the real Tray and deedles.dev/tray on a private D-Bus
// session bus, and reads the result the way a tray host does: the
// item's IconPixmap property and the menu's GetLayout. Each operation
// makes the same calls, in the same order, as the code in
// internal/ui named in its comment. Run by
// .agents/skills/verify-tray/scripts/check-tray.

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"deedles.dev/trayscale/internal/tsutil"
	"github.com/godbus/dbus/v5"
	"tailscale.com/ipn"
)

// fvWatcher is a StatusNotifierWatcher that records registrations.
type fvWatcher struct {
	m    sync.Mutex
	regs []string
}

func (w *fvWatcher) RegisterStatusNotifierItem(service string) *dbus.Error {
	w.m.Lock()
	defer w.m.Unlock()
	w.regs = append(w.regs, service)
	return nil
}

var (
	fvAddr  string
	fvHost  *dbus.Conn
	fvWatch *fvWatcher
)

func fvStartBus(t *testing.T) {
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not found")
	}
	cmd := exec.Command(daemon, "--session", "--nofork", "--print-address", "--address=unix:dir="+t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	fvAddr = strings.TrimSpace(addr)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", fvAddr)

	fvHost, err = dbus.Connect(fvAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fvHost.Close() })
	fvWatch = new(fvWatcher)
	if err := fvHost.Export(fvWatch, "/StatusNotifierWatcher", "org.kde.StatusNotifierWatcher"); err != nil {
		t.Fatal(err)
	}
	if reply, err := fvHost.RequestName("org.kde.StatusNotifierWatcher", 0); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("own watcher name: %v %v", reply, err)
	}
}

// The statuses App.update passes to Tray.Update.
var (
	fvOffline  = tsutil.FVTrayStatus(ipn.Stopped, "", netip.Prefix{}, false)
	fvOnline   = tsutil.FVTrayStatus(ipn.Running, "laptop", netip.MustParsePrefix("100.64.0.2/32"), false)
	fvExit     = tsutil.FVTrayStatus(ipn.Running, "laptop", netip.MustParsePrefix("100.64.0.2/32"), true)
	fvNoAddr   = tsutil.FVTrayStatus(ipn.Running, "laptop", netip.Prefix{}, false)
	fvStatuses = map[string]*tsutil.IPNStatus{
		"tailscaled reports Stopped":                    fvOffline,
		"tailscaled reports Running":                    fvOnline,
		"tailscaled reports Running with an exit node":  fvExit,
		"tailscaled reports Running without an address": fvNoAddr,
	}
)

func fvProfile(id, name string) ipn.LoginProfile {
	return ipn.LoginProfile{ID: ipn.ProfileID(id), Name: name}
}

// The profile lists Profiles sends.
var fvProfileLists = map[string]*tsutil.ProfileStatus{
	"profiles A and B, A current": {Profile: fvProfile("a", "alice"), Profiles: []ipn.LoginProfile{fvProfile("a", "alice"), fvProfile("b", "bob")}},
	"profiles A and B, B current": {Profile: fvProfile("b", "bob"), Profiles: []ipn.LoginProfile{fvProfile("a", "alice"), fvProfile("b", "bob")}},
	"profiles A and B, B renamed": {Profile: fvProfile("a", "alice"), Profiles: []ipn.LoginProfile{fvProfile("a", "alice"), fvProfile("b", "bob_work")}},
	"profiles B and A, A current": {Profile: fvProfile("a", "alice"), Profiles: []ipn.LoginProfile{fvProfile("b", "bob"), fvProfile("a", "alice")}},
	"profile A alone":             {Profile: fvProfile("a", "alice"), Profiles: []ipn.LoginProfile{fvProfile("a", "alice")}},
}

var fvTrayOps = []string{
	"the tray-icon setting turns on",
	"the tray-icon setting turns off",
	"tailscaled reports Stopped",
	"tailscaled reports Running",
	"tailscaled reports Running with an exit node",
	"tailscaled reports Running without an address",
	"profiles A and B, A current",
	"profiles A and B, B current",
	"profiles A and B, B renamed",
	"profiles B and A, A current",
	"profile A alone",
	"a profile switch hold starts",
	"a profile switch hold ends",
}

// fvApp holds the App fields the tray calls read.
type fvApp struct {
	props    *fvProps
	tray     *Tray
	ipn      *tsutil.IPNStatus
	profiles *tsutil.ProfileStatus
	hold     bool
	// Every Tray made, so done can close them all.
	made []*Tray
}

func (a *fvApp) step(op string, seq []string) {
	switch {
	case op == "the tray-icon setting turns on":
		// App.initTray and startTray.
		if a.tray == nil {
			a.tray = new(Tray)
			a.made = append(a.made, a.tray)
		}
		if err := a.tray.Start(a.profiles); err != nil {
			a.props.t.Fatalf("Start: %v", err)
		}
		if a.ipn != nil {
			a.tray.Update(a.ipn)
		}
		a.tray.SetSwitching(a.hold)
	case op == "the tray-icon setting turns off":
		// The tray-icon case of App.Run's settings handler.
		a.tray.Close()
		a.tray = nil
	case fvStatuses[op] != nil:
		// The IPNStatus case of App.update, through showIPN.
		a.ipn = fvStatuses[op]
		a.tray.Update(a.ipn)
	case fvProfileLists[op] != nil:
		// The ProfileStatus case of App.update.
		a.profiles = fvProfileLists[op]
		if a.tray != nil {
			a.tray.SetProfiles(a.profiles)
			a.tray.SetActiveProfile(a.profiles.Profile.ID)
		}
	case op == "a profile switch hold starts", op == "a profile switch hold ends":
		// App.setSwitching. A hold only starts on an IPNStatus.
		on := op == "a profile switch hold starts"
		if on && a.ipn == nil {
			return
		}
		a.hold = on
		a.tray.SetSwitching(on)
	default:
		a.props.t.Fatalf("unknown op %q", op)
	}
	a.check(strings.Join(seq, "\n"))
}

// fvNode is a menu item as GetLayout returns it.
type fvNode struct {
	props    map[string]any
	children []fvNode
}

func fvParse(v []any) fvNode {
	n := fvNode{props: map[string]any{}}
	for k, p := range v[1].(map[string]dbus.Variant) {
		n.props[k] = p.Value()
	}
	for _, c := range v[2].([]dbus.Variant) {
		n.children = append(n.children, fvParse(c.Value().([]any)))
	}
	return n
}

func (n fvNode) label() string {
	if n.props["type"] == "separator" {
		return "---"
	}
	s, _ := n.props["label"].(string)
	return s
}

func (n fvNode) enabled() bool {
	e, ok := n.props["enabled"].(bool)
	return !ok || e
}

// fvItemNames lists the item bus names on the bus.
func fvItemNames() []string {
	var names []string
	fvHost.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names)
	return slices.DeleteFunc(names, func(n string) bool { return !strings.HasPrefix(n, "org.freedesktop.StatusNotifierItem-") })
}

// view reads the item and its menu as a host does.
func fvView(name string) (icon []byte, root fvNode, err error) {
	obj := fvHost.Object(name, "/StatusNotifierItem")
	v, err := obj.GetProperty("org.kde.StatusNotifierItem.IconPixmap")
	if err != nil {
		return nil, fvNode{}, err
	}
	var pix []struct {
		W, H int32
		Data []byte
	}
	if err := dbus.Store([]any{v.Value()}, &pix); err != nil {
		return nil, fvNode{}, err
	}
	if len(pix) == 1 {
		icon = pix[0].Data
	}
	var rev uint32
	var layout []any
	call := fvHost.Object(name, "/StatusNotifierMenu").Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{})
	if call.Err != nil {
		return nil, fvNode{}, call.Err
	}
	rev = call.Body[0].(uint32)
	_ = rev
	layout = call.Body[1].([]any)
	return icon, fvParse(layout), nil
}

func (a *fvApp) check(trace string) {
	p := a.props
	names := fvItemNames()
	running := a.tray != nil
	want := 0
	if running {
		want = 1
	}
	p.check("OneItemWhileOn", len(names) == want, "%d tray items on the bus with the setting %v: %v\n%v", len(names), map[bool]string{true: "on", false: "off"}[running], names, trace)
	if !running || len(names) != 1 {
		return
	}
	icon, root, err := fvView(names[0])
	if err != nil {
		p.t.Fatalf("read the tray as a host: %v\n%v", err, trace)
	}

	// What the menu should show, from App's state.
	status := a.ipn
	wantIcon := statusIconInactive.Data
	online, exit, connected := false, false, false
	selfTitle := "Not connected"
	if status != nil {
		online = status.Online()
		exit = status.ExitNodeActive()
		if self, ok := status.Self(); ok && status.SelfAddr().IsValid() {
			connected = true
			selfTitle = fmt.Sprintf("%v (%v)", self.DisplayName(true), status.SelfAddr())
		}
		switch {
		case !online:
		case exit:
			wantIcon = statusIconExitNode.Data
		default:
			wantIcon = statusIconActive.Data
		}
	}
	p.check("IconMatchesStatus", slices.Equal(icon, wantIcon), "tray icon is not the one for the latest status\n%v", trace)

	type row struct {
		label   string
		enabled bool
	}
	connLabel, exitLabel := "Connect", "Enable exit node"
	if online {
		connLabel = "Disconnect"
	}
	if exit {
		exitLabel = "Disable exit node"
	}
	wantRows := []row{
		{"Show", true}, {"---", true},
		{connLabel, !a.hold},
		{exitLabel, connected && !a.hold},
		{"This machine: " + selfTitle, connected && !a.hold},
	}
	var got []row
	for _, c := range root.children {
		got = append(got, row{c.label(), c.enabled()})
	}
	gotItems := slices.DeleteFunc(slices.Clone(got), func(r row) bool { return r.label == "Switch account" })
	wantAll := append(slices.Clone(wantRows), row{"---", true}, row{"Quit", true})
	p.check("ItemsMatchStatus", slices.Equal(gotItems, wantAll), "menu items %v, want %v\n%v", gotItems, wantAll, trace)

	// The account submenu.
	var profiles []ipn.LoginProfile
	var active ipn.ProfileID
	if a.profiles != nil {
		profiles, active = a.profiles.Profiles, a.profiles.Profile.ID
	}
	idx := slices.IndexFunc(root.children, func(n fvNode) bool { return n.label() == "Switch account" })
	if len(profiles) <= 1 {
		p.check("AccountMenuMatchesProfiles", idx < 0, "Switch account shown with %d profiles\n%v", len(profiles), trace)
		return
	}
	if idx < 0 {
		p.check("AccountMenuMatchesProfiles", false, "no Switch account with %d profiles\n%v", len(profiles), trace)
		return
	}
	p.check("AccountMenuPlaced", idx == len(root.children)-3, "Switch account at %d of %v, not just above the Quit separator\n%v", idx, got, trace)
	acct := root.children[idx]
	p.check("AccountMenuDisabledWhileHeld", acct.enabled() == !a.hold, "Switch account enabled = %v with hold = %v\n%v", acct.enabled(), a.hold, trace)
	var gotLabels, wantLabels []string
	var on []string
	for _, c := range acct.children {
		gotLabels = append(gotLabels, c.label())
		if c.props["toggle-type"] != "radio" {
			gotLabels = append(gotLabels, "(not radio)")
		}
		if st, _ := c.props["toggle-state"].(int32); st == 1 {
			on = append(on, c.label())
		}
	}
	var wantOn []string
	for _, pr := range profiles {
		l := strings.ReplaceAll(pr.Name, "_", "__")
		wantLabels = append(wantLabels, l)
		if pr.ID == active {
			wantOn = append(wantOn, l)
		}
	}
	p.check("AccountMenuMatchesProfiles", slices.Equal(gotLabels, wantLabels), "Switch account lists %v, want %v\n%v", gotLabels, wantLabels, trace)
	p.check("CurrentProfileChecked", slices.Equal(on, wantOn), "checked %v, want %v\n%v", on, wantOn, trace)
}

func (a *fvApp) fingerprint() string {
	names := fvItemNames()
	view := ""
	if len(names) == 1 {
		icon, root, _ := fvView(names[0])
		view = fmt.Sprintf("%x %v", len(icon), root)
	}
	ipnName, profName := "", ""
	for k, v := range fvStatuses {
		if v == a.ipn {
			ipnName = k
		}
	}
	for k, v := range fvProfileLists {
		if v == a.profiles {
			profName = k
		}
	}
	return fmt.Sprintf("on=%v hold=%v ipn=%q profiles=%q switching=%v view=%v", a.tray != nil, a.hold, ipnName, profName, a.tray != nil && a.tray.switching, view)
}

func (a *fvApp) done() {
	for _, t := range a.made {
		t.Close()
	}
	// Let the bus drop the closed connections' names.
	for i := 0; i < 100 && len(fvItemNames()) > 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFVTray(t *testing.T) {
	fvStartBus(t)
	depth := 4
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	props := fvNewProps(t, []string{"OneItemWhileOn", "IconMatchesStatus", "ItemsMatchStatus", "AccountMenuMatchesProfiles", "AccountMenuPlaced", "AccountMenuDisabledWhileHeld", "CurrentProfileChecked"})
	fvExplore(t, depth, fvTrayOps,
		func() *fvApp {
			a := &fvApp{props: props}
			// App.Run starts the tray when the setting is on.
			a.step("the tray-icon setting turns on", []string{"the app starts with the tray-icon setting on"})
			return a
		},
		func(a *fvApp, op string, seq []string) { a.step(op, seq) },
		(*fvApp).fingerprint, (*fvApp).done)
	props.report()
}
