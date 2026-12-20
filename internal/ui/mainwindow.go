package ui

import (
	"cmp"
	"context"
	_ "embed"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gobj"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/listmodels"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/metadata"
	"deedles.dev/trayscale/internal/peersearch"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

var (
	//go:embed mainwindow.ui
	mainWindowXML string

	//go:embed menu.ui
	menuXML string
)

// The main window's template carries menu.ui's menus, which its menu
// buttons refer to by id.
var mainWindowClass = gobj.Widget[MainWindow](gobj.WidgetSpec{
	Name:     "TrayscaleMainWindow",
	Parent:   adw.ApplicationWindowGLibType,
	Template: strings.Replace(mainWindowXML, "</interface>", menuXML[strings.Index(menuXML, "<menu "):strings.LastIndex(menuXML, "</interface>")]+"</interface>", 1),
})

type MainWindow struct {
	gobj.Base

	app *App

	MainWindow       *adw.ApplicationWindow `gtk:"-"`
	ToastOverlay     *adw.ToastOverlay
	SplitView        *adw.NavigationSplitView
	StatusSwitch     *gtk.Switch
	MainMenuButton   *gtk.MenuButton
	PeerSearchButton *gtk.ToggleButton
	PeerSearchBar    *gtk.SearchBar
	PeerSearchEntry  *gtk.SearchEntry
	PeersSidebar     *adw.ViewSwitcherSidebar
	PeersStack       *adw.ViewStack
	WorkSpinner      *adw.Spinner
	ProfileDropDown  *gtk.DropDown
	SwitchSpinner    *adw.Spinner
	ContentView      *adw.ToolbarView
	PageMenuButton   *gtk.MenuButton

	pages         map[string]Page
	stackPages    map[string]*adw.ViewStackPage // Each holds a reference.
	stackOrder    []string
	stackSections map[string]string
	showOffline   bool
	peerQuery     string
	ipn           *tsutil.IPNStatus
	engine        *tsutil.EngineStatus
	sidebarHold   int

	profileModel     *gobj.List[profileEntry]
	updatingProfiles bool
	activeProfileID  ipn.ProfileID
}

type profileEntry struct {
	ID    ipn.ProfileID
	Name  string
	Label string
}

func compareProfileEntry(a, b profileEntry) int {
	return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.ID, b.ID))
}

func profileEntries(profiles []ipn.LoginProfile, private bool) []profileEntry {
	labels := tsutil.ProfileLabels(profiles, private)
	entries := make([]profileEntry, len(profiles))
	for i, p := range profiles {
		entries[i] = profileEntry{
			ID:    p.ID,
			Name:  p.Name,
			Label: labels[p.ID],
		}
	}
	return entries
}

func setupProfileDropDown(dd *gtk.DropDown) {
	buttonFactory := gtk.NewSignalListItemFactory()
	defer buttonFactory.Unref()
	gutil.Connect(buttonFactory, buttonFactory.ConnectSetup, func(_ gtk.SignalListItemFactory, itemPtr uintptr) {
		item := gtk.ListItemNewFromInternalPtr(itemPtr)
		label := gtk.NewLabel("")
		label.SetXalign(0)
		item.SetChild(&label.Widget)
		label.Unref()
	})
	gutil.Connect(buttonFactory, buttonFactory.ConnectBind, func(_ gtk.SignalListItemFactory, itemPtr uintptr) {
		item := gtk.ListItemNewFromInternalPtr(itemPtr)
		obj := item.GetItem()
		if obj == nil {
			return
		}
		defer obj.Unref()
		child := item.GetChild()
		if child == nil {
			return
		}
		defer child.Unref()
		gutil.MustCast[gtk.Label](child, gtk.LabelGLibType()).SetText(gobj.Item[profileEntry](obj).Label)
	})
	dd.SetFactory(&buttonFactory.ListItemFactory)

	bound := make(map[uintptr]*gtk.ListItem)
	updateSelected := func(item *gtk.ListItem) {
		child := item.GetChild()
		if child == nil {
			return
		}
		defer child.Unref()
		icon := child.GetLastChild()
		if icon == nil {
			return
		}
		defer icon.Unref()
		obj := item.GetItem()
		if obj != nil {
			defer obj.Unref()
		}
		sel := dd.GetSelectedItem()
		if sel != nil {
			defer sel.Unref()
		}
		if obj != nil && sel != nil && obj.GoPointer() == sel.GoPointer() {
			icon.SetOpacity(1)
		} else {
			icon.SetOpacity(0)
		}
	}
	gutil.ConnectNotify(dd, "selected-item", func() {
		for _, item := range bound {
			updateSelected(item)
		}
	})

	listFactory := gtk.NewSignalListItemFactory()
	defer listFactory.Unref()
	gutil.Connect(listFactory, listFactory.ConnectSetup, func(_ gtk.SignalListItemFactory, itemPtr uintptr) {
		item := gtk.ListItemNewFromInternalPtr(itemPtr)
		box := gtk.NewBox(gtk.OrientationHorizontalValue, 0)
		label := gtk.NewLabel("")
		label.SetXalign(0)
		icon := gtk.NewImageFromIconName("object-select-symbolic")
		icon.SetOpacity(0)
		box.Append(&label.Widget)
		label.Unref()
		box.Append(&icon.Widget)
		icon.Unref()
		item.SetChild(&box.Widget)
		box.Unref()
	})
	gutil.Connect(listFactory, listFactory.ConnectBind, func(_ gtk.SignalListItemFactory, itemPtr uintptr) {
		item := gtk.ListItemNewFromInternalPtr(itemPtr)
		bound[itemPtr] = item
		obj := item.GetItem()
		if obj == nil {
			return
		}
		defer obj.Unref()
		child := item.GetChild()
		if child == nil {
			return
		}
		defer child.Unref()
		if label := child.GetFirstChild(); label != nil {
			gutil.MustCast[gtk.Label](label, gtk.LabelGLibType()).SetText(gobj.Item[profileEntry](obj).Label)
			label.Unref()
		}
		updateSelected(item)
	})
	gutil.Connect(listFactory, listFactory.ConnectUnbind, func(_ gtk.SignalListItemFactory, itemPtr uintptr) {
		delete(bound, itemPtr)
	})
	dd.SetListFactory(&listFactory.ListItemFactory)
}

func NewMainWindow(app *App) *MainWindow {
	win := mainWindowClass.New()
	win.MainWindow = adw.ApplicationWindowNewFromInternalPtr(win.GoPointer())
	win.app = app
	win.pages = make(map[string]Page)
	win.stackPages = make(map[string]*adw.ViewStackPage)
	win.showOffline = true
	if app.settings != nil {
		win.showOffline = app.settings.GetBoolean("show-offline-peers")
	}

	win.MainWindow.SetApplication(&app.app.Application)

	gutil.ConnectNotify(win.PeersStack, "visible-child-name", func() {
		page := win.pages[win.PeersStack.GetVisibleChildName()]

		var actions *gio.SimpleActionGroup
		if page != nil {
			actions = page.Actions()
		}
		if actions != nil {
			win.MainWindow.InsertActionGroup("peer", actions)
		} else {
			removeActionGroup(&win.MainWindow.Widget, "peer")
		}
		win.PageMenuButton.SetSensitive(actions != nil)
	})

	win.profileModel = gobj.NewList(compareProfileEntry)
	win.ProfileDropDown.SetModel(win.profileModel.Model())
	setupProfileDropDown(win.ProfileDropDown)

	gutil.Connect(win.StatusSwitch, win.StatusSwitch.ConnectStateSet, func(_ gtk.Switch, s bool) bool {
		if s == win.StatusSwitch.GetState() {
			return false
		}
		win.setStatus(context.TODO(), s)
		return true
	})

	gutil.ConnectNotify(win.ProfileDropDown, "selected-item", func() {
		if win.updatingProfiles {
			return
		}

		sel := win.ProfileDropDown.GetSelectedItem()
		if sel == nil {
			return
		}
		defer sel.Unref()
		profile := gobj.Item[profileEntry](sel)
		if profile.ID == win.activeProfileID {
			return
		}

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			err := app.profiles.Switch(ctx, profile.ID)
			if err != nil {
				slog.Error("failed to switch profiles", "err", err, "id", profile.ID, "name", profile.Name)
				gutil.IdleAdd(func() {
					app.notify(locale.Get("Switch account"), err.Error())
				})
			}
		}()
	})
	// Nothing reports a profile that isn't the current one being
	// deleted, so the list could be stale.
	onDropDownPopup(win.ProfileDropDown, app.profiles.Refresh)
	// Nothing reports a profile that isn't the current one being
	// deleted, so check whenever the user comes back to the window.
	onWindowActive(&win.MainWindow.Window, app.profiles.Refresh)

	contentVariant := glib.NewVariantString("content").RefSink()
	gutil.Connect(win.PeersSidebar, win.PeersSidebar.ConnectActivated, func(adw.ViewSwitcherSidebar) {
		win.SplitView.ActivateActionVariant("navigation.push", contentVariant)
	})
	gutil.OnFinalize(win.PeersSidebar, contentVariant.Unref)

	win.initPeerSearch()

	return win
}

func (win *MainWindow) initPeerSearch() {
	win.PeerSearchBar.SetKeyCaptureWidget(&win.MainWindow.Widget)
	win.PeerSearchBar.ConnectEntry(win.PeerSearchEntry)

	gutil.ConnectNotify(win.PeerSearchButton, "active", func() {
		win.PeerSearchBar.SetSearchMode(win.PeerSearchButton.GetActive())
	})
	gutil.ConnectNotify(win.PeerSearchBar, "search-mode-enabled", func() {
		searching := win.PeerSearchBar.GetSearchMode()
		if win.PeerSearchButton.GetActive() != searching {
			win.PeerSearchButton.SetActive(searching)
		}
		if !searching {
			win.PeerSearchEntry.SetText("")
			win.setPeerQuery("")
		}
	})
	gutil.Connect(win.PeerSearchEntry, win.PeerSearchEntry.ConnectSearchChanged, func(gtk.SearchEntry) {
		win.setPeerQuery(win.PeerSearchEntry.GetText())
	})
}

func (win *MainWindow) OpenPeerSearch() {
	win.PeerSearchBar.SetSearchMode(true)
	win.PeerSearchEntry.GrabFocus()
}

// holdSidebar detaches the sidebar from the stack until the returned
// function is called. AdwViewSwitcherSidebar rebuilds all of its rows
// whenever the stack's pages change, so adding or removing pages one at
// a time with it attached takes time quadratic in the number of pages.
// Holds nest. The sidebar is reattached, and rebuilt once, when the
// last one is released.
func (win *MainWindow) holdSidebar() (release func()) {
	if win.sidebarHold == 0 {
		win.PeersSidebar.SetStack(nil)
	}
	win.sidebarHold++
	return func() {
		win.sidebarHold--
		if win.sidebarHold == 0 {
			win.PeersSidebar.SetStack(win.PeersStack)
		}
	}
}

func (win *MainWindow) addPage(name string, page Page) {
	win.pages[name] = page
	if old := win.stackPages[name]; old != nil {
		old.Unref()
	}
	vp := win.PeersStack.AddNamed(page.Widget(), name)
	win.stackPages[name] = vp
	win.stackOrder = append(win.stackOrder, name)
	delete(win.stackSections, name)
	page.Bind(vp)
}

// viewStackPage is the name and the (borrowed) ViewStackPage of one
// page in the stack.
type viewStackPage struct {
	name string
	page *adw.ViewStackPage
}

func (win *MainWindow) viewStackPages() []viewStackPage {
	// GtkSelectionModel is a GListModel.
	model := &gio.ListModelBase{Ptr: win.PeersStack.GetPages().GoPointer()}
	defer gutil.Obj(model).Unref()

	pages := make([]viewStackPage, 0, model.GetNItems())
	for _, obj := range listmodels.Objects(model) {
		vp, ok := gutil.Cast[adw.ViewStackPage](obj, adw.ViewStackPageGLibType())
		if !ok {
			continue
		}
		// The stack keeps the page alive after the model's item
		// reference is dropped.
		pages = append(pages, viewStackPage{name: vp.GetName(), page: vp})
	}
	return pages
}

func (win *MainWindow) removePage(name string, page Page) {
	reselect := win.PeersStack.GetVisibleChildName() == name

	delete(win.pages, name)
	if i := slices.Index(win.stackOrder, name); i >= 0 {
		win.PeersStack.Remove(page.Widget())
		win.stackOrder = slices.Delete(win.stackOrder, i, i+1)
	}
	if vp := win.stackPages[name]; vp != nil {
		vp.Unref()
		delete(win.stackPages, name)
	}
	delete(win.stackSections, name)
	page.Widget().Unref()

	if !reselect || len(win.stackOrder) == 0 {
		return
	}
	win.PeersStack.SetVisibleChildName(win.stackOrder[0])
}

// Dispose releases the window's pages and Go-side references when the
// window is destroyed.
func (win *MainWindow) Dispose() {
	for _, page := range win.pages {
		page.Widget().Unref()
	}
	clear(win.pages)
	for _, vp := range win.stackPages {
		vp.Unref()
	}
	clear(win.stackPages)
	win.stackOrder = nil
	clear(win.stackSections)
	if win.profileModel != nil {
		win.profileModel.Unref()
		win.profileModel = nil
	}
}

func (win *MainWindow) Update(status tsutil.Status) {
	switch status := status.(type) {
	case *tsutil.IPNStatus:
		if !status.Online() {
			// Pages made after reconnecting would show its counters.
			win.engine = nil
		}
		win.updateStatusSwitch(status.Online())

		win.updatePeers(status)

	case *tsutil.FileStatus:
		if self, ok := win.pages["self"].(*SelfPage); ok {
			self.UpdateFiles(status)
		}

	case *tsutil.ProfileStatus:
		win.updateProfiles(status)

	case *tsutil.EngineStatus:
		win.engine = status
		for _, page := range win.pages {
			page.Update(status)
		}
	}
}

// SetSwitching greys out the window and shows a spinner by the
// profile drop-down while a profile switch is in progress.
func (win *MainWindow) SetSwitching(switching bool) {
	win.SwitchSpinner.SetVisible(switching)
	for _, w := range []*gtk.Widget{
		&win.StatusSwitch.Widget,
		&win.ProfileDropDown.Widget,
		&win.PeerSearchButton.Widget,
		&win.PeerSearchBar.Widget,
		&win.PeersSidebar.Widget,
		&win.ContentView.Widget,
	} {
		w.SetSensitive(!switching)
	}
}

// updateStatusSwitch shows online on the status switch. It only calls
// SetActive if that changes anything, as SetActive stops a running
// toggle animation even when it doesn't, leaving the switch stuck
// partway.
func (win *MainWindow) updateStatusSwitch(online bool) {
	win.StatusSwitch.SetState(online)
	if win.StatusSwitch.GetActive() != online {
		win.StatusSwitch.SetActive(online)
	}
}

func (win *MainWindow) SetShowOffline(show bool) {
	if win.showOffline == show {
		return
	}
	win.showOffline = show
	win.applyLayout(win.ipn)
}

func (win *MainWindow) setPeerQuery(q string) {
	q = strings.TrimSpace(q)
	if win.peerQuery == q {
		return
	}
	win.peerQuery = q
	win.applyLayout(win.ipn)
}

func (win *MainWindow) applyLayout(status *tsutil.IPNStatus) {
	if status == nil {
		return
	}
	layout := sidebarLayout(maps.Keys(win.pages), status, win.showOffline, win.peerQuery)
	names := sidebarNames(layout)
	if !slices.Equal(win.stackOrder, names) {
		defer win.holdSidebar()()
		win.restack(names)
	}
	win.applySections(layout)
}

func (win *MainWindow) updatePeers(status *tsutil.IPNStatus) {
	win.ipn = status
	if !status.Online() {
		if _, ok := win.pages["offline"]; !ok {
			win.addPage("offline", offlinePageClass.New())
		}
		win.updatePages(status)
		return
	}

	win.ensureSectionPages(status)

	var newPeers []tailcfg.StableNodeID
	for id, peer := range status.Peers {
		if _, ok := win.pages[string(id)]; ok {
			continue
		}
		if tsutil.IsMullvad(peer) || tsutil.IsShareeNode(peer) {
			continue
		}
		newPeers = append(newPeers, id)
	}
	if len(newPeers) > 0 {
		defer win.holdSidebar()()
	}
	for _, id := range newPeers {
		page := NewPeerPage(win.app, status, status.Peers[id])
		win.addPage(string(id), page)
		if win.engine != nil {
			page.Update(win.engine)
		}
	}

	win.updatePages(status)
}

func (win *MainWindow) ensureSectionPages(status *tsutil.IPNStatus) {
	self, hasSelf := status.Self()
	if hasSelf && win.pages["self"] == nil {
		win.addPage("self", NewSelfPage(win.app, status))
	}
	if hasSelf && tsutil.CanMullvad(self) && win.pages["mullvad"] == nil {
		win.addPage("mullvad", NewMullvadPage(win.app, status))
	}
}

func (win *MainWindow) updatePages(status *tsutil.IPNStatus) {
	var remove []string
	for name, page := range win.pages {
		ok := page.Update(status)
		if !ok {
			remove = append(remove, name)
		}
	}
	if len(remove) > 0 {
		defer win.holdSidebar()()
	}
	for _, name := range remove {
		win.removePage(name, win.pages[name])
	}

	win.applyLayout(status)
}

func (win *MainWindow) stackPageNames() []string {
	vps := win.viewStackPages()
	names := make([]string, 0, len(vps))
	for _, vp := range vps {
		names = append(names, vp.name)
	}
	return names
}

// sidebarPage is one sidebar row. section is the header this page
// starts, or empty if it continues the previous section.
type sidebarPage struct {
	name    string
	section string
}

type peerSortEntry struct {
	name  string
	title string
	peer  tailcfg.NodeView
}

func sidebarNames(layout []sidebarPage) []string {
	names := make([]string, len(layout))
	for i, p := range layout {
		names[i] = p.name
	}
	return names
}

func appendPeerGroup(layout []sidebarPage, entries []peerSortEntry, section string) []sidebarPage {
	for i, e := range entries {
		p := sidebarPage{name: e.name}
		if i == 0 {
			p.section = section
		}
		layout = append(layout, p)
	}
	return layout
}

func sortPeerEntries(entries []peerSortEntry) {
	slices.SortFunc(entries, func(a, b peerSortEntry) int {
		return cmp.Or(
			cmp.Compare(a.title, b.title),
			tsutil.ComparePeers(a.peer, b.peer),
		)
	})
}

func sidebarLayout(pageNames iter.Seq[string], status *tsutil.IPNStatus, showOffline bool, query string) []sidebarPage {
	var hasSelf, hasMullvad, hasOffline bool
	var peerNames []string
	for name := range pageNames {
		switch name {
		case "self":
			hasSelf = true
		case "mullvad":
			hasMullvad = true
		case "offline":
			hasOffline = true
		default:
			peerNames = append(peerNames, name)
		}
	}

	if !status.Online() {
		if hasOffline {
			return []sidebarPage{{name: "offline"}}
		}
		return nil
	}
	if query != "" {
		return searchSidebarLayout(peerNames, status, query)
	}

	var exits, others, offline []peerSortEntry
	for _, name := range peerNames {
		peer, ok := status.Peers[tailcfg.StableNodeID(name)]
		if !ok || !peer.Valid() || tsutil.IsShareeNode(peer) {
			continue
		}
		entry := peerSortEntry{name: name, title: peerName(peer), peer: peer}
		if peerIsExitNodeOption(peer) {
			exits = append(exits, entry)
			continue
		}
		if !peerIsOnline(peer) {
			if showOffline {
				offline = append(offline, entry)
			}
			continue
		}
		others = append(others, entry)
	}
	sortPeerEntries(exits)
	sortPeerEntries(others)
	sortPeerEntries(offline)

	total := len(exits) + len(others) + len(offline)
	if hasSelf {
		total++
	}
	if hasMullvad {
		total++
	}
	layout := make([]sidebarPage, 0, total)
	if hasSelf {
		layout = append(layout, sidebarPage{name: "self", section: locale.Get("This machine")})
	}
	if hasMullvad {
		layout = append(layout, sidebarPage{name: "mullvad", section: locale.Get("Exit Nodes")})
		layout = appendPeerGroup(layout, exits, "")
	} else {
		layout = appendPeerGroup(layout, exits, locale.Get("Exit Nodes"))
	}
	layout = appendPeerGroup(layout, others, locale.Get("Online"))
	layout = appendPeerGroup(layout, offline, locale.Get("Offline"))
	return layout
}

func searchSidebarLayout(peerNames []string, status *tsutil.IPNStatus, query string) []sidebarPage {
	type hit struct {
		name  string
		title string
		peer  tailcfg.NodeView
		score int
	}
	tokens := strings.Fields(query)
	var hits []hit
	for _, name := range peerNames {
		peer, ok := status.Peers[tailcfg.StableNodeID(name)]
		if !ok || !peer.Valid() || tsutil.IsShareeNode(peer) {
			continue
		}
		score, match := peersearch.Score(peer, tokens)
		if !match {
			continue
		}
		hits = append(hits, hit{name: name, title: peerName(peer), peer: peer, score: score})
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(a.title, b.title),
			tsutil.ComparePeers(a.peer, b.peer),
		)
	})
	layout := make([]sidebarPage, len(hits))
	for i, h := range hits {
		layout[i] = sidebarPage{name: h.name}
	}
	return layout
}

func (win *MainWindow) restack(order []string) {
	visible := win.PeersStack.GetVisibleChildName()

	kept := make([]string, 0, min(len(win.stackOrder), len(order)))
	for _, name := range win.stackOrder {
		if len(kept) < len(order) && name == order[len(kept)] {
			kept = append(kept, name)
			continue
		}
		if page := win.pages[name]; page != nil {
			win.PeersStack.Remove(page.Widget())
		}
	}
	win.stackOrder = kept

	for _, name := range order[len(kept):] {
		if page := win.pages[name]; page != nil {
			win.addPage(name, page)
		}
	}
	win.restoreVisible(visible)
}

// ShowPage makes the named page visible, closing the peer search if it
// hides the page. It returns false if there is no such page.
func (win *MainWindow) ShowPage(name string) bool {
	if win.pages[name] == nil {
		return false
	}
	if !slices.Contains(win.stackOrder, name) {
		win.PeerSearchBar.SetSearchMode(false)
	}
	win.PeersStack.SetVisibleChildName(name)
	return win.PeersStack.GetVisibleChildName() == name
}

// ShowMullvadNode shows the Mullvad page with the given exit node
// revealed.
func (win *MainWindow) ShowMullvadNode(id tailcfg.StableNodeID) bool {
	page, ok := win.pages["mullvad"].(*MullvadPage)
	if !ok || !win.ShowPage("mullvad") {
		return false
	}
	page.Reveal(id)
	return true
}

func (win *MainWindow) restoreVisible(name string) {
	if name != "" && slices.Contains(win.stackOrder, name) {
		if win.PeersStack.GetVisibleChildName() != name {
			win.PeersStack.SetVisibleChildName(name)
		}
		return
	}
	if len(win.stackOrder) > 0 {
		win.PeersStack.SetVisibleChildName(win.stackOrder[0])
	}
}

func (win *MainWindow) applySections(layout []sidebarPage) {
	held := false
	for _, p := range layout {
		if win.stackSections[p.name] == p.section {
			continue
		}
		vp := win.stackPages[p.name]
		if vp == nil {
			continue
		}
		if !held {
			defer win.holdSidebar()()
			held = true
		}
		vp.SetStartsSection(p.section != "")
		vp.SetSectionTitle(p.section)
		if win.stackSections == nil {
			win.stackSections = make(map[string]string, 4)
		}
		if p.section == "" {
			delete(win.stackSections, p.name)
		} else {
			win.stackSections[p.name] = p.section
		}
	}
}

func (win *MainWindow) updateProfiles(status *tsutil.ProfileStatus) {
	win.updatingProfiles = true
	defer func() { win.updatingProfiles = false }()

	win.activeProfileID = status.Profile.ID

	win.profileModel.Set(profileEntries(status.Profiles, metadata.Private))

	var idx uint32
	for entry := range win.profileModel.All() {
		if entry.ID == status.Profile.ID {
			win.ProfileDropDown.SetSelected(idx)
			break
		}
		idx++
	}
}

// onDropDownPopup calls f each time dd's list pops up. GtkDropDown has
// no signal for that, so this watches the popover it shows the list in.
func onDropDownPopup(dd *gtk.DropDown, f func()) {
	for child := range gutil.WidgetChildren(&dd.Widget) {
		if gutil.IsA(child, gtk.PopoverGLibType()) {
			gutil.Connect(child, child.ConnectShow, func(gtk.Widget) { f() })
			return
		}
	}
	slog.Error("drop down has no popover")
}

// onWindowActive calls f each time w becomes the active window, as
// when the user switches to it.
func onWindowActive(w *gtk.Window, f func()) {
	gutil.ConnectNotify(w, "is-active", func() {
		if w.IsActive() {
			f()
		}
	})
}

func (win *MainWindow) Toast(msg string) {
	toast := adw.NewToast(msg)
	toast.SetTimeout(3)
	win.ToastOverlay.AddToast(toast) // Takes ownership.
}

// removeActionGroup removes the action group inserted into w under
// prefix, if any. puregotk calls GoPointer on interface arguments, so a
// nil group can't be passed; a wrapper around NULL can.
func removeActionGroup(w *gtk.Widget, prefix string) {
	w.InsertActionGroup(prefix, &gio.SimpleActionGroup{})
}

// setStatus starts Tailscale if s is true and stops it otherwise. The
// status updates that follow set the switch, unless it couldn't try,
// in which case it's turned back. It doesn't block.
func (win *MainWindow) setStatus(ctx context.Context, s bool) {
	app := win.app
	sw := win.StatusSwitch
	// Keep the switch alive until the result is back on the main
	// thread, in case the window is closed in the meantime.
	sw.Ref()

	go func() {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		sent, err := app.setRunning(ctx, s)
		if err != nil {
			slog.Error("set Tailscale status", "err", err)
			app.toast(locale.Get("Failed to start or stop Tailscale"))
		}
		gutil.IdleAdd(func() {
			if !sent {
				sw.SetActive(!s)
			}
			sw.Unref()
		})
	}()
}
