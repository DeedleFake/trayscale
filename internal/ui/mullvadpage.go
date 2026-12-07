package ui

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"strings"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gobj"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/peersearch"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/tailcfg"
)

//go:embed mullvadpage.ui
var mullvadPageXML string

var mullvadPageClass = gobj.Widget[MullvadPage](gobj.WidgetSpec{
	Name:     "TrayscaleMullvadPage",
	Parent:   adw.BinGLibType,
	Template: mullvadPageXML,
})

type MullvadPage struct {
	gobj.Base

	app       *App
	stackPage *adw.ViewStackPage

	Page         *adw.StatusPage
	SearchEntry  *gtk.SearchEntry
	LocationList *gtk.ListBox
	EmptyLabel   *gtk.Label

	locations      map[string]*adw.ExpanderRow // Each holds a reference.
	locsByPtr      map[uintptr]string
	exitNodes      map[tailcfg.StableNodeID]*mullvadExitNodeRow
	rowsByPtr      map[uintptr]*mullvadExitNodeRow
	searchTokens   []string
	updateGen      uint64
	activeCountry  string
	stackTitle     string
	needsAttention bool
	empty          bool
}

func NewMullvadPage(a *App, status *tsutil.IPNStatus) *MullvadPage {
	page := mullvadPageClass.New()
	page.app = a
	page.locations = make(map[string]*adw.ExpanderRow)
	page.locsByPtr = make(map[uintptr]string)
	page.exitNodes = make(map[tailcfg.StableNodeID]*mullvadExitNodeRow)
	page.rowsByPtr = make(map[uintptr]*mullvadExitNodeRow)

	setSortFunc(page.LocationList, page.compareListRows)
	setFilterFunc(page.LocationList, page.listRowVisible)

	gutil.Connect(page.SearchEntry, page.SearchEntry.ConnectSearchChanged, func(gtk.SearchEntry) {
		page.setQuery(page.SearchEntry.GetText())
	})

	return page
}

func (page *MullvadPage) setQuery(q string) {
	tokens := strings.Fields(q)
	if slices.Equal(tokens, page.searchTokens) {
		return
	}
	page.searchTokens = tokens
	page.applySearch()
}

func (page *MullvadPage) searching() bool {
	return len(page.searchTokens) > 0
}

func (page *MullvadPage) listRowVisible(row *gtk.ListBoxRow) bool {
	if node := page.rowsByPtr[row.GoPointer()]; node != nil {
		return page.searching() && node.match
	}
	return !page.searching()
}

func (page *MullvadPage) compareListRows(r1, r2 *gtk.ListBoxRow) int {
	if page.searching() {
		n1 := page.rowsByPtr[r1.GoPointer()]
		n2 := page.rowsByPtr[r2.GoPointer()]
		if n1 != nil && n2 != nil {
			return cmp.Or(
				cmp.Compare(n2.score, n1.score),
				strings.Compare(n1.title, n2.title),
				strings.Compare(string(n1.id), string(n2.id)),
			)
		}
		return strings.Compare(r1.GetName(), r2.GetName())
	}
	return strings.Compare(page.expanderTitle(r1), page.expanderTitle(r2))
}

func (page *MullvadPage) expanderTitle(row *gtk.ListBoxRow) string {
	if title, ok := page.locsByPtr[row.GoPointer()]; ok {
		return title
	}
	return row.GetName()
}

func (page *MullvadPage) Actions() *gio.SimpleActionGroup {
	return nil
}

func (page *MullvadPage) Dispose() {
	for _, node := range page.exitNodes {
		node.row.Unref()
	}
	clear(page.exitNodes)
	clear(page.rowsByPtr)
	for _, loc := range page.locations {
		loc.Unref()
	}
	clear(page.locations)
	clear(page.locsByPtr)
}

func (page *MullvadPage) Bind(stackPage *adw.ViewStackPage) {
	page.stackPage = stackPage
	title := page.stackTitle
	if title == "" {
		title = locale.Get("Mullvad Exit Nodes")
	}
	stackPage.SetTitle(title)
	stackPage.SetIconName("network-workgroup-symbolic")
	stackPage.SetNeedsAttention(page.needsAttention)
}

func (page *MullvadPage) Update(s tsutil.Status) bool {
	status, ok := s.(*tsutil.IPNStatus)
	if !ok {
		return true
	}
	if !status.Online() {
		return false
	}

	self, ok := status.Self()
	if !ok {
		return true
	}
	if !tsutil.CanMullvad(self) {
		return false
	}

	var exitNodeID tailcfg.StableNodeID
	if exitNode := status.ExitNode(); exitNode.Valid() {
		exitNodeID = exitNode.StableID()
	}

	page.updateGen++
	gen := page.updateGen
	var exitNodeCountryCode string
	var exitLoc tailcfg.LocationView
	nodesChanged := false
	for id, peer := range status.Peers {
		if !tsutil.IsMullvad(peer) {
			continue
		}
		exitNode := id == exitNodeID

		row, existed := page.exitNodes[id]
		if !existed {
			row = page.getExitNodeRow(peer)
			nodesChanged = true
		} else if row.peer != peer {
			row.peer = peer
			info := peer.Hostinfo()
			city := info.Location().City()
			hostname := info.Hostname()
			row.sortCity, row.sortState = splitCityState(city)
			page.setNodeTitle(row, page.searching())
			if row.hostname != hostname {
				row.hostname = hostname
				row.row.SetSubtitle(hostname)
			}
		}
		row.seen = gen
		row.sw.set(exitNode)

		if exitNode {
			exitLoc = peer.Hostinfo().Location()
			exitNodeCountryCode = exitLoc.CountryCode()
		}
	}
	for id, row := range page.exitNodes {
		if row.seen != gen {
			delete(page.exitNodes, id)
			page.removeNodeRow(row)
			nodesChanged = true
		}
	}

	if page.activeCountry != exitNodeCountryCode {
		if old := page.locations[page.activeCountry]; old != nil {
			old.SetSubtitle("")
		}
		if cur := page.locations[exitNodeCountryCode]; cur != nil {
			cur.SetSubtitle(locale.Get("Current exit node location"))
		}
		page.activeCountry = exitNodeCountryCode
	}

	var title string
	needsAttention := exitNodeCountryCode != ""
	if needsAttention {
		title = mullvadLongLocationName(exitLoc)
	} else {
		title = locale.Get("Mullvad Exit Nodes")
	}
	if page.stackTitle != title {
		page.stackTitle = title
		if page.stackPage != nil {
			page.stackPage.SetTitle(title)
		}
	}
	if page.needsAttention != needsAttention {
		page.needsAttention = needsAttention
		if page.stackPage != nil {
			page.stackPage.SetNeedsAttention(needsAttention)
		}
	}

	if nodesChanged {
		page.applySearch()
	}
	return true
}

func (page *MullvadPage) applySearch() {
	searching := page.searching()
	anyMatch := false
	for _, node := range page.exitNodes {
		match := true
		score := 0
		if searching {
			score, match = peersearch.ScoreFields(mullvadSearchFields(node.peer), page.searchTokens)
		}
		node.score = score
		node.match = match
		if match {
			anyMatch = true
		}
		page.setNodeTitle(node, searching)
		page.setNodeFlat(node, searching)
	}

	empty := searching && !anyMatch
	if page.empty != empty {
		page.empty = empty
		page.LocationList.SetVisible(!empty)
		page.EmptyLabel.SetVisible(empty)
	}
	if empty {
		return
	}
	page.LocationList.InvalidateFilter()
	page.LocationList.InvalidateSort()
}

// expanderRevealDelay is long enough for an AdwExpanderRow's reveal
// animation to finish.
const expanderRevealDelay = 300 * time.Millisecond

// Reveal expands the location containing the given exit node and
// scrolls it into view.
func (page *MullvadPage) Reveal(id tailcfg.StableNodeID) {
	node := page.exitNodes[id]
	if node == nil {
		return
	}
	if page.searching() {
		page.SearchEntry.SetText("")
		page.setQuery("")
	}
	focus := func() {
		if page.exitNodes[id] == node {
			node.row.GrabFocus()
		}
	}
	if loc := page.locations[node.country]; loc != nil && !node.flat && !loc.GetExpanded() {
		loc.SetExpanded(true)
		// Focusing the row is what scrolls it into view, but while
		// the expander's reveal animation runs, the row has no real
		// size yet, so focusing it then only scrolls to the expander.
		gutil.TimeoutAdd(expanderRevealDelay, focus)
		return
	}
	// The row can't take focus until the newly visible page has been
	// mapped.
	gutil.IdleAdd(focus)
}

func (page *MullvadPage) setNodeTitle(node *mullvadExitNodeRow, searching bool) {
	loc := node.peer.Hostinfo().Location()
	title := loc.City()
	if searching {
		title = mullvadLongLocationName(loc)
	}
	if node.title == title {
		return
	}
	node.title = title
	node.row.SetTitle(title)
}

func (page *MullvadPage) setNodeFlat(node *mullvadExitNodeRow, flat bool) {
	if node.flat == flat {
		return
	}
	loc := page.locations[node.country]
	if flat {
		if loc != nil {
			loc.Remove(&node.row.Widget)
		}
		page.LocationList.Append(&node.row.Widget)
		node.flat = true
		return
	}
	page.LocationList.Remove(&node.row.Widget)
	if loc != nil {
		loc.AddRow(&node.row.Widget)
	}
	node.flat = false
}

func (page *MullvadPage) removeNodeRow(node *mullvadExitNodeRow) {
	delete(page.rowsByPtr, node.row.GoPointer())
	if node.flat {
		page.LocationList.Remove(&node.row.Widget)
	} else if loc := page.locations[node.country]; loc != nil {
		loc.Remove(&node.row.Widget)
	}
	node.row.Unref()
	if page.countryHasNodes(node.country) {
		return
	}
	if loc := page.locations[node.country]; loc != nil {
		delete(page.locations, node.country)
		delete(page.locsByPtr, loc.GoPointer())
		if page.activeCountry == node.country {
			page.activeCountry = ""
		}
		page.LocationList.Remove(&loc.Widget)
		loc.Unref()
	}
}

func (page *MullvadPage) countryHasNodes(code string) bool {
	for _, node := range page.exitNodes {
		if node.country == code {
			return true
		}
	}
	return false
}

func mullvadSearchFields(peer tailcfg.NodeView) iter.Seq[string] {
	return func(yield func(string) bool) {
		if !peer.Valid() {
			return
		}
		hi := peer.Hostinfo()
		if hi.Valid() {
			if !yield(hi.Hostname()) {
				return
			}
			if loc := hi.Location(); loc.Valid() {
				city := loc.City()
				for _, s := range []string{city, loc.Country(), loc.CountryCode(), loc.CityCode(), usStateName(city)} {
					if s == "" {
						continue
					}
					if !yield(s) {
						return
					}
				}
			}
		}
		yield(strings.TrimSuffix(peer.Name(), "."))
	}
}

func (page *MullvadPage) getLocationRow(loc tailcfg.LocationView) *adw.ExpanderRow {
	if row, ok := page.locations[loc.CountryCode()]; ok {
		return row
	}

	title := mullvadLocationName(loc)
	row := adw.NewExpanderRow()
	row.SetName(loc.CountryCode())
	row.SetTitle(title)
	setSortFunc(gutil.ExpanderRowListBox(row), func(r1, r2 *gtk.ListBoxRow) int {
		n1 := page.rowsByPtr[r1.GoPointer()]
		n2 := page.rowsByPtr[r2.GoPointer()]
		if n1 == nil || n2 == nil {
			return 0
		}
		return cmp.Or(
			strings.Compare(n1.sortState, n2.sortState),
			strings.Compare(n1.sortCity, n2.sortCity),
			strings.Compare(n1.hostname, n2.hostname),
		)
	})

	page.locations[loc.CountryCode()] = row
	page.locsByPtr[row.GoPointer()] = title
	page.LocationList.Append(&row.Widget)
	return row
}

func (page *MullvadPage) getExitNodeRow(peer tailcfg.NodeView) *mullvadExitNodeRow {
	if row, ok := page.exitNodes[peer.StableID()]; ok {
		return row
	}

	info := peer.Hostinfo()
	loc := info.Location()
	city := loc.City()
	hostname := info.Hostname()
	sortCity, sortState := splitCityState(city)

	row := adw.NewSwitchRow()
	row.SetName(string(peer.StableID()))
	row.SetTitle(city)
	row.SetSubtitle(hostname)

	sw := rowSwitch(row)
	sw.SetMarginTop(12)
	sw.SetMarginBottom(12)

	locRow := page.getLocationRow(loc)
	node := &mullvadExitNodeRow{
		id:        peer.StableID(),
		country:   loc.CountryCode(),
		row:       row,
		sw:        cachedSwitch{sw: sw},
		peer:      peer,
		title:     city,
		sortCity:  sortCity,
		sortState: sortState,
		hostname:  hostname,
		flat:      page.searching(),
	}
	gutil.Connect(sw, sw.ConnectStateSet, func(_ gtk.Switch, s bool) bool {
		if s == sw.GetState() {
			return false
		}
		node.sw.synced = false

		if s {
			err := tsutil.AdvertiseExitNode(context.TODO(), false)
			if err != nil {
				slog.Error("disable exit node advertisement", "err", err)
				// Continue anyways.
			}
		}

		var err error
		if s {
			err = tsutil.ExitNode(context.TODO(), peer.StableID())
		} else {
			err = tsutil.DisableExitNode(context.TODO())
		}
		if err != nil {
			slog.Error("set exit node", "err", err)
			sw.SetActive(!s)
			return true
		}
		return true
	})

	page.rowsByPtr[row.GoPointer()] = node
	page.exitNodes[peer.StableID()] = node
	if node.flat {
		page.LocationList.Append(&row.Widget)
	} else {
		locRow.AddRow(&row.Widget)
	}
	return node
}

type mullvadExitNodeRow struct {
	id        tailcfg.StableNodeID
	country   string
	row       *adw.SwitchRow // Holds a reference.
	sw        cachedSwitch
	peer      tailcfg.NodeView
	title     string
	sortCity  string
	sortState string
	hostname  string
	score     int
	match     bool
	flat      bool
	seen      uint64
}

func mullvadLongLocationName(loc tailcfg.LocationView) string {
	return fmt.Sprintf(
		"%v %v, %v",
		countryCodeToFlag(loc.CountryCode()),
		loc.City(),
		loc.Country(),
	)
}

func mullvadLocationName(loc tailcfg.LocationView) string {
	return fmt.Sprintf(
		"%v %v",
		countryCodeToFlag(loc.CountryCode()),
		loc.Country(),
	)
}

func countryCodeToFlag(code string) string {
	var raw [2]rune
	for i, c := range code {
		raw[i] = 127397 + c
	}

	return string(raw[:])
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

// splitCityState splits a trailing two-letter uppercase state suffix,
// matching `^(.*),?\s+([A-Z]{2})$` without regexp overhead.
func splitCityState(str string) (city, state string) {
	n := len(str)
	if n < 3 {
		return str, ""
	}
	a, b := str[n-2], str[n-1]
	if a < 'A' || a > 'Z' || b < 'A' || b > 'Z' || !isASCIISpace(str[n-3]) {
		return str, ""
	}
	end := n - 3
	if strings.IndexByte(str[:end], '\n') >= 0 {
		for end > 0 && isASCIISpace(str[end-1]) {
			end--
		}
		if strings.IndexByte(str[:end], '\n') >= 0 {
			return str, ""
		}
	}
	return str[:end], str[n-2:]
}

func usStateName(city string) string {
	_, code := splitCityState(city)
	return usStateNames[code]
}
