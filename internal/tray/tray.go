package tray

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"slices"
	"sync"
	"unique"

	"deedles.dev/tray"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
)

var (
	//go:embed status-icon-active.png
	statusIconActiveData []byte
	statusIconActive     = decode(statusIconActiveData)

	//go:embed status-icon-inactive.png
	statusIconInactiveData []byte
	statusIconInactive     = decode(statusIconInactiveData)

	//go:embed status-icon-exit-node.png
	statusIconExitNodeData []byte
	statusIconExitNode     = decode(statusIconExitNodeData)

	selfHandle       = unique.Make("self")
	connToggleHandle = unique.Make("connToggle")
	exitToggleHandle = unique.Make("exitToggle")
	statusIconHandle = unique.Make("statusIcon")
)

func decode(data []byte) tray.Pixmap {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}
	return tray.ToPixmap(img)
}

func handler(f func()) tray.MenuItemProp {
	return tray.MenuItemHandler(tray.ClickedHandler(func(data any, timestamp uint32) error {
		f()
		return nil
	}))
}

type Tray struct {
	OnShow          func()
	OnConnToggle    func()
	OnExitToggle    func()
	OnSelfNode      func()
	OnProfileSwitch func(ipn.ProfileID)
	OnQuit          func()

	// OnAccountsOpen, if non-nil, is called when the account submenu
	// opens, on hosts that report that.
	OnAccountsOpen func()

	m    sync.Mutex
	item *tray.Item
	prev map[unique.Handle[string]][]any

	showItem       *tray.MenuItem
	connToggleItem *tray.MenuItem
	exitToggleItem *tray.MenuItem
	selfNodeItem   *tray.MenuItem
	quitSep        *tray.MenuItem
	accountItem    *tray.MenuItem
	accountIDs     []ipn.ProfileID
	profileItems   map[ipn.ProfileID]*tray.MenuItem
	profileNames   map[ipn.ProfileID]string
	activeID       ipn.ProfileID
	quitItem       *tray.MenuItem

	last      *tsutil.IPNStatus
	switching bool
}

// Start registers the tray icon. The menu shows a disconnected state
// until the first call to Update.
func (t *Tray) Start(profiles *tsutil.ProfileStatus) error {
	if t.item != nil {
		return nil
	}

	t.m.Lock()
	defer t.m.Unlock()

	item, err := tray.New(
		tray.ItemID("dev.deedles.Trayscale"),
		tray.ItemTitle("Trayscale"),
		tray.ItemIconPixmap(&statusIconInactive),
		tray.ItemHandler(tray.ActivateHandler(func(x, y int) error {
			t.OnShow()
			return nil
		})),
	)
	if err != nil {
		return err
	}
	t.item = item
	t.prev = make(map[unique.Handle[string]][]any)

	menu := item.Menu()

	t.profileItems = make(map[ipn.ProfileID]*tray.MenuItem)
	t.profileNames = make(map[ipn.ProfileID]string)

	t.showItem, _ = menu.AddChild(tray.MenuItemLabel(locale.Get("Show")), handler(t.OnShow))
	menu.AddChild(tray.MenuItemType(tray.Separator))
	t.connToggleItem, _ = menu.AddChild(
		tray.MenuItemLabel(connToggleText(false)),
		handler(t.OnConnToggle),
	)
	t.exitToggleItem, _ = menu.AddChild(
		tray.MenuItemLabel(locale.Get("Enable exit node")),
		tray.MenuItemEnabled(false),
		handler(t.OnExitToggle),
	)
	t.selfNodeItem, _ = menu.AddChild(
		tray.MenuItemLabel(locale.Get("This machine: %v", locale.Get("Not connected"))),
		tray.MenuItemEnabled(false),
		handler(t.OnSelfNode),
	)
	t.quitSep, _ = menu.AddChild(tray.MenuItemType(tray.Separator))
	t.quitItem, _ = menu.AddChild(tray.MenuItemLabel(locale.Get("Quit")), handler(t.OnQuit))
	t.syncAccounts(profiles)

	return nil
}

func (t *Tray) Close() error {
	if t == nil {
		return nil
	}

	t.m.Lock()
	defer t.m.Unlock()

	if t.item == nil {
		return nil
	}

	err := t.item.Close()
	t.item = nil
	t.prev = nil
	t.last = nil
	t.accountItem = nil
	t.quitSep = nil
	t.accountIDs = nil
	t.profileItems = nil
	t.profileNames = nil
	t.activeID = ""
	return err
}

func (t *Tray) Update(s tsutil.Status) {
	if t == nil {
		return
	}

	status, ok := s.(*tsutil.IPNStatus)
	if !ok {
		return
	}

	t.m.Lock()
	defer t.m.Unlock()

	t.update(status)
}

func (t *Tray) dirty(key unique.Handle[string], vals ...any) bool {
	prev := t.prev[key]
	if slices.Equal(vals, prev) {
		return false
	}

	t.prev[key] = vals
	return true
}

// SetSwitching disables the menu's Tailscale items while a profile
// switch is in progress, and enables them again after.
func (t *Tray) SetSwitching(switching bool) {
	if t == nil {
		return
	}

	t.m.Lock()
	defer t.m.Unlock()

	if t.switching == switching {
		return
	}
	t.switching = switching
	if t.accountItem != nil {
		t.accountItem.SetProps(tray.MenuItemEnabled(!switching))
	}
	if t.last != nil {
		t.update(t.last)
	}
}

func (t *Tray) update(status *tsutil.IPNStatus) {
	if t.item == nil {
		return
	}
	t.last = status

	selfTitle, connected := selfTitle(status)
	connToggleLabel := connToggleText(status.Online())
	exitToggleLabel := exitToggleText(status)
	enabled := connected && !t.switching

	t.updateStatusIcon(status)

	if t.dirty(selfHandle, selfTitle, enabled) {
		t.selfNodeItem.SetProps(
			tray.MenuItemLabel(locale.Get("This machine: %v", selfTitle)),
			tray.MenuItemEnabled(enabled),
		)
	}

	if t.dirty(connToggleHandle, connToggleLabel, t.switching) {
		t.connToggleItem.SetProps(
			tray.MenuItemLabel(connToggleLabel),
			tray.MenuItemEnabled(!t.switching),
		)
	}

	if t.dirty(exitToggleHandle, exitToggleLabel, enabled) {
		t.exitToggleItem.SetProps(
			tray.MenuItemLabel(exitToggleLabel),
			tray.MenuItemEnabled(enabled),
		)
	}
}

func (t *Tray) updateStatusIcon(status *tsutil.IPNStatus) {
	newIcon := statusIcon(status)
	if !t.dirty(statusIconHandle, newIcon) {
		return
	}

	t.item.SetProps(tray.ItemIconPixmap(newIcon))
}

func statusIcon(status *tsutil.IPNStatus) *tray.Pixmap {
	if !status.Online() {
		return &statusIconInactive
	}
	if status.ExitNodeActive() {
		return &statusIconExitNode
	}
	return &statusIconActive
}

func selfTitle(status *tsutil.IPNStatus) (string, bool) {
	self, ok := status.Self()
	if !ok {
		return locale.Get("Not connected"), false
	}
	addr := status.SelfAddr()
	if !addr.IsValid() {
		return locale.Get("Not connected"), false
	}

	return fmt.Sprintf("%v (%v)", self.DisplayName(true), addr), true
}

func connToggleText(online bool) string {
	if online {
		return locale.Get("Disconnect")
	}

	return locale.Get("Connect")
}

func exitToggleText(status *tsutil.IPNStatus) string {
	if status.ExitNodeActive() {
		// TODO: Show some actual information about the current exit node?
		return locale.Get("Disable exit node")
	}

	return locale.Get("Enable exit node")
}

func (t *Tray) SetProfiles(ps *tsutil.ProfileStatus) {
	if t == nil {
		return
	}

	t.m.Lock()
	defer t.m.Unlock()

	if t.item == nil {
		return
	}
	t.syncAccounts(ps)
}

func (t *Tray) syncAccounts(ps *tsutil.ProfileStatus) {
	var profiles []ipn.LoginProfile
	var active ipn.ProfileID
	if ps != nil {
		profiles = ps.Profiles
		active = ps.Profile.ID
	}
	if len(profiles) <= 1 {
		t.clearAccountMenu()
		return
	}

	ids := make([]ipn.ProfileID, len(profiles))
	for i, p := range profiles {
		ids[i] = p.ID
	}
	labels := profileLabels(profiles)
	if t.accountItem == nil || !slices.Equal(t.accountIDs, ids) {
		t.rebuildAccountMenu(profiles, active, ids, labels)
		return
	}
	for _, p := range profiles {
		label := escapeMnemonics(labels[p.ID])
		if t.profileNames[p.ID] == label {
			continue
		}
		t.profileItems[p.ID].SetProps(tray.MenuItemLabel(label))
		t.profileNames[p.ID] = label
	}
}

func (t *Tray) clearAccountMenu() {
	if t.accountItem != nil {
		t.accountItem.Remove()
		t.accountItem = nil
	}
	t.profileItems = make(map[ipn.ProfileID]*tray.MenuItem)
	t.profileNames = make(map[ipn.ProfileID]string)
	t.accountIDs = nil
	t.activeID = ""
}

func (t *Tray) rebuildAccountMenu(profiles []ipn.LoginProfile, active ipn.ProfileID, ids []ipn.ProfileID, labels map[ipn.ProfileID]string) {
	if t.accountItem == nil {
		root := t.item.Menu()
		t.accountItem, _ = root.AddChild(
			tray.MenuItemLabel(locale.Get("Switch account")),
			tray.MenuItemEnabled(!t.switching),
			tray.MenuItemHandler(func(id tray.MenuEventID, _ any, _ uint32) error {
				if id == tray.Opened && t.OnAccountsOpen != nil {
					t.OnAccountsOpen()
				}
				return nil
			}),
		)
	} else {
		for _, item := range t.profileItems {
			item.Remove()
		}
	}

	t.profileItems = make(map[ipn.ProfileID]*tray.MenuItem, len(profiles))
	t.profileNames = make(map[ipn.ProfileID]string, len(profiles))
	var activeID ipn.ProfileID
	for _, p := range profiles {
		id := p.ID
		label := escapeMnemonics(labels[id])
		state := tray.Off
		if id == active {
			state = tray.On
			activeID = id
		}
		child, _ := t.accountItem.AddChild(
			tray.MenuItemLabel(label),
			tray.MenuItemToggleType(tray.Radio),
			tray.MenuItemToggleState(state),
			handler(func() {
				if t.OnProfileSwitch != nil {
					t.OnProfileSwitch(id)
				}
			}),
		)
		t.profileItems[id] = child
		t.profileNames[id] = label
	}
	if t.quitSep != nil {
		t.accountItem.MoveBefore(t.quitSep)
	}
	t.accountIDs = ids
	t.activeID = activeID
}

func (t *Tray) SetActiveProfile(id ipn.ProfileID) {
	if t == nil {
		return
	}

	t.m.Lock()
	defer t.m.Unlock()

	if t.profileItems[id] == nil || id == t.activeID {
		return
	}
	if old := t.profileItems[t.activeID]; old != nil {
		old.SetProps(tray.MenuItemToggleState(tray.Off))
	}
	t.profileItems[id].SetProps(tray.MenuItemToggleState(tray.On))
	t.activeID = id
}
