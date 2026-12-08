package ui

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gobj"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/tsutil"
	"deedles.dev/xiter"
	"github.com/inhies/go-bytesize"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

//go:embed selfpage.ui
var selfPageXML string

var selfPageClass = gobj.Widget[SelfPage](gobj.WidgetSpec{
	Name:     "TrayscaleSelfPage",
	Parent:   adw.BinGLibType,
	Template: selfPageXML,
})

type selfIPNCache struct {
	init             bool
	prefs            ipn.PrefsView
	stackTitle       string
	hostname         string
	fqdn             string
	exitNodeRowInit  bool
	exitNodeSubtitle string
	exitNodeActive   bool
}

type SelfPage struct {
	gobj.Base

	app       *App
	stackPage *adw.ViewStackPage
	peer      tailcfg.NodeView
	actions   *gio.SimpleActionGroup

	Page                 *adw.StatusPage
	IPList               *gtk.ListBox
	OptionsGroup         *adw.PreferencesGroup
	ExitNodeRow          *adw.ActionRow
	ExitNodeIcon         *gtk.Image
	AdvertiseExitNodeRow *adw.SwitchRow
	AllowLANAccessRow    *adw.SwitchRow
	AcceptRoutesRow      *adw.SwitchRow
	AcceptDNSRow         *adw.SwitchRow
	AdvertisedRoutesList *gtk.ListBox
	AdvertiseRouteButton *gtk.Button
	NetCheckGroup        *adw.PreferencesGroup
	NetCheckButton       *gtk.Button
	LastNetCheckRow      *adw.ActionRow
	LastNetCheck         *gtk.Label
	UDPRow               *adw.ActionRow
	UDP                  *gtk.Image
	IPv4Row              *adw.ActionRow
	IPv4Icon             *gtk.Image
	IPv4Addr             *gtk.Label
	IPv6Row              *adw.ActionRow
	IPv6Icon             *gtk.Image
	IPv6Addr             *gtk.Label
	UPnPRow              *adw.ActionRow
	UPnP                 *gtk.Image
	PMPRow               *adw.ActionRow
	PMP                  *gtk.Image
	PCPRow               *adw.ActionRow
	PCP                  *gtk.Image
	CaptivePortalRow     *adw.ActionRow
	CaptivePortal        *gtk.Image
	PreferredDERPRow     *adw.ActionRow
	PreferredDERP        *gtk.Label
	DERPLatencies        *adw.ExpanderRow
	FilesList            *gtk.ListBox

	addrModel  *gobj.List[netip.Addr]
	routeModel *gobj.List[netip.Prefix]
	fileModel  *gobj.List[apitype.WaitingFile]
	fileProf   ipn.ProfileID // the profile fileModel's files are from

	incomingFiles int
	exitNode      tailcfg.NodeView
	latencyRows   []*adw.ActionRow
	switches      map[*adw.SwitchRow]*cachedSwitch
	ipn           selfIPNCache
}

func NewSelfPage(a *App, status *tsutil.IPNStatus) *SelfPage {
	page := selfPageClass.New()
	page.init(a, status)
	return page
}

func (page *SelfPage) init(a *App, status *tsutil.IPNStatus) {
	page.app = a
	page.peer, _ = status.Self()
	page.switches = make(map[*adw.SwitchRow]*cachedSwitch, 4)

	page.actions = gio.NewSimpleActionGroup()

	addPageAction(page.actions, gio.NewSimpleAction("copyFQDN", nil), func(*glib.Variant) {
		a.clip(strings.TrimSuffix(page.peer.Name(), "."))
		a.win.Toast(locale.Get("Copied FQDN to clipboard"))
	})

	page.addrModel = gobj.NewList(netip.Addr.Compare)
	gobj.BindListBox(page.IPList, page.addrModel, func(addr netip.Addr) *gtk.Widget {
		return a.copyRow(addr.String())
	})
	setPlaceholder(page.IPList, locale.Get("No addresses."))

	page.routeModel = gobj.NewList(netip.Prefix.Compare)
	gobj.BindListBox(page.AdvertisedRoutesList, page.routeModel, page.routeRow)
	setPlaceholder(page.AdvertisedRoutesList, locale.Get("No advertised routes."))

	page.fileModel = gobj.NewList(func(f1, f2 apitype.WaitingFile) int { return cmp.Compare(f1.Name, f2.Name) })
	gobj.BindListBox(page.FilesList, page.fileModel, page.fileRow)
	setPlaceholder(page.FilesList, locale.Get("No incoming files."))
	if a.waiting != nil {
		page.fileModel.Set(a.waiting.Files)
		page.fileProf = a.waiting.Profile
		page.incomingFiles = len(a.waiting.Files)
	}

	gutil.Connect(page.ExitNodeRow, page.ExitNodeRow.ConnectActivated, func(adw.ActionRow) {
		page.showExitNode()
	})

	page.connectSwitch(page.AdvertiseExitNodeRow, "advertise exit node", func(s bool) error {
		if s {
			err := tsutil.DisableExitNode(context.TODO())
			if err != nil {
				slog.Error("disable existing exit node", "err", err)
				// Continue anyways.
			}
		}
		return tsutil.AdvertiseExitNode(context.TODO(), s)
	})
	page.connectSwitch(page.AllowLANAccessRow, "allow LAN access", func(s bool) error {
		return tsutil.AllowLANAccess(context.TODO(), s)
	})
	page.connectSwitch(page.AcceptRoutesRow, "accept routes", func(s bool) error {
		return tsutil.AcceptRoutes(context.TODO(), s)
	})
	page.connectSwitch(page.AcceptDNSRow, "accept DNS", func(s bool) error {
		return tsutil.AcceptDNS(context.TODO(), s)
	})

	gutil.Connect(page.AdvertiseRouteButton, page.AdvertiseRouteButton.ConnectClicked, func(gtk.Button) {
		Prompt{
			Heading:     locale.Get("Add IP Prefix"),
			Placeholder: "10.0.0.0/24",
			Responses: []PromptResponse{
				{ID: "cancel", Label: locale.Get("_Cancel")},
				{ID: "add", Label: locale.Get("_Add"), Appearance: adw.ResponseSuggestedValue, Default: true},
			},
		}.Show(a, "", func(response, val string) {
			if response != "add" {
				return
			}

			p, err := netip.ParsePrefix(val)
			if err != nil {
				slog.Error("parse prefix", "err", err)
				return
			}

			prefs, err := tsutil.Prefs(context.TODO())
			if err != nil {
				slog.Error("get prefs", "err", err)
				return
			}

			err = tsutil.AdvertiseRoutes(
				context.TODO(),
				append(prefs.AdvertiseRoutes, p),
			)
			if err != nil {
				slog.Error("advertise routes", "err", err)
				return
			}
		})
	})

	type latencyEntry = xiter.Pair[string, time.Duration]
	gutil.Connect(page.NetCheckButton, page.NetCheckButton.ConnectClicked, func(gtk.Button) {
		r, dm, err := tsutil.NetCheck(context.TODO(), true)
		if err != nil {
			slog.Error("netcheck", "err", err)
			return
		}

		page.LastNetCheck.SetText(formatTime(time.Now()))
		page.UDPRow.SetVisible(true)
		page.UDP.SetFromGicon(boolIcon(r.UDP))
		page.IPv4Row.SetVisible(true)
		page.IPv4Icon.SetVisible(!r.IPv4)
		page.IPv4Icon.SetFromGicon(boolIcon(r.IPv4))
		page.IPv4Addr.SetVisible(r.IPv4)
		page.IPv4Addr.SetText(r.GlobalV4.String())
		page.IPv6Row.SetVisible(true)
		page.IPv6Icon.SetVisible(!r.IPv6)
		page.IPv6Icon.SetFromGicon(boolIcon(r.IPv6))
		page.IPv6Addr.SetVisible(r.IPv6)
		page.IPv6Addr.SetText(r.GlobalV6.String())
		page.UPnPRow.SetVisible(true)
		page.UPnP.SetFromGicon(optBoolIcon(r.UPnP))
		page.PMPRow.SetVisible(true)
		page.PMP.SetFromGicon(optBoolIcon(r.PMP))
		page.PCPRow.SetVisible(true)
		page.PCP.SetFromGicon(optBoolIcon(r.PCP))
		page.CaptivePortalRow.SetVisible(true)
		page.CaptivePortal.SetFromGicon(optBoolIcon(r.CaptivePortal))
		page.PreferredDERPRow.SetVisible(true)
		page.PreferredDERP.SetText(dm.Regions[r.PreferredDERP].RegionName)

		page.DERPLatencies.SetVisible(true)
		namedLats := func(yield func(latencyEntry) bool) {
			for id, latency := range r.RegionLatency {
				named := xiter.P(dm.Regions[id].RegionName, latency)
				if !yield(named) {
					return
				}
			}
		}
		sortedLats := slices.SortedFunc(namedLats, func(p1, p2 latencyEntry) int { return cmp.Compare(p1.V2, p2.V2) })
		page.setLatencies(sortedLats)
	})
}

// connectSwitch connects a switch row to set, which applies a new
// state. On error the switch flips back.
func (page *SelfPage) connectSwitch(row *adw.SwitchRow, what string, set func(bool) error) {
	sw := rowSwitch(row)
	cs := &cachedSwitch{sw: sw}
	page.switches[row] = cs
	gutil.Connect(sw, sw.ConnectStateSet, func(_ gtk.Switch, s bool) bool {
		if s == sw.GetState() {
			return false
		}
		cs.synced = false

		err := set(s)
		if err != nil {
			slog.Error(what, "err", err)
			sw.SetActive(!s)
			return true
		}
		return true
	})
}

func (page *SelfPage) routeRow(route netip.Prefix) *gtk.Widget {
	removeButton := gtk.NewButtonFromIconName("list-remove-symbolic")
	removeButton.SetMarginTop(12)
	removeButton.SetMarginBottom(12)
	removeButton.SetHasFrame(false)
	removeButton.SetTooltipText(locale.Get("Remove"))
	gutil.Connect(removeButton, removeButton.ConnectClicked, func(gtk.Button) {
		routes := slices.Collect(xiter.Filter(page.routeModel.All(), func(p netip.Prefix) bool {
			return p.Compare(route) != 0
		}))
		err := tsutil.AdvertiseRoutes(context.TODO(), routes)
		if err != nil {
			slog.Error("advertise routes", "err", err)
			return
		}
	})

	row := routeActionRow(route)
	row.AddSuffix(&removeButton.Widget)
	removeButton.Unref()
	return &row.Widget
}

func (page *SelfPage) fileRow(file apitype.WaitingFile) *gtk.Widget {
	a := page.app

	saveButton := gtk.NewButtonFromIconName("document-save-symbolic")
	saveButton.SetMarginTop(12)
	saveButton.SetMarginBottom(12)
	saveButton.SetHasFrame(false)
	saveButton.SetTooltipText(locale.Get("Save"))
	gutil.Connect(saveButton, saveButton.ConnectClicked, func(gtk.Button) {
		profile := page.fileProf
		dialog := gtk.NewFileDialog()
		defer dialog.Unref() // The operation keeps it alive.
		dialog.SetModal(true)
		dialog.SetInitialName(file.Name)
		dialog.Save(&a.win.MainWindow.Window, nil, &gutil.AsyncCallback, gutil.Async(func(res *gio.AsyncResultBase) {
			f, err := dialog.SaveFinish(res)
			if err = gutil.Err(err); err != nil || f == nil {
				if !gutil.ErrHasCode(err, int(gtk.DialogErrorDismissedValue)) {
					slog.Error("save file", "err", err)
				}
				return
			}

			go func() {
				err := a.saveFile(context.TODO(), profile, file, f)
				gutil.IdleAdd(gutil.Obj(f).Unref)
				if errors.Is(err, tsutil.ErrProfileChanged) {
					a.toast(locale.Get("Not saved because the account changed"))
				}
			}()
		}))
	})

	deleteButton := gtk.NewButtonFromIconName("edit-delete-symbolic")
	deleteButton.SetMarginTop(12)
	deleteButton.SetMarginBottom(12)
	deleteButton.SetHasFrame(false)
	deleteButton.SetTooltipText(locale.Get("Delete"))
	gutil.Connect(deleteButton, deleteButton.ConnectClicked, func(gtk.Button) {
		profile := page.fileProf
		Confirmation{
			Heading: locale.Get("Delete file?"),
			Body:    locale.Get("If you delete this file, you will no longer be able to save it to your local machine."),
			Accept:  locale.Get("_Delete"),
			Reject:  locale.Get("_Cancel"),
		}.Show(a, func(accept bool) {
			if accept {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()

					err := a.files.Delete(ctx, profile, file.Name)
					if errors.Is(err, tsutil.ErrProfileChanged) {
						a.toast(locale.Get("Not deleted because the account changed"))
						return
					}
					if err != nil {
						slog.Error("delete file", "err", err)
						a.toast(locale.Get("Failed to delete file"))
					}
				}()
			}
		})
	})

	row := adw.NewActionRow()
	row.AddSuffix(&saveButton.Widget)
	row.AddSuffix(&deleteButton.Widget)
	saveButton.Unref()
	deleteButton.Unref()
	row.SetTitle(file.Name)
	row.SetSubtitle(bytesize.ByteSize(file.Size).String())
	return &row.Widget
}

func (page *SelfPage) Actions() *gio.SimpleActionGroup {
	return page.actions
}

func (page *SelfPage) Dispose() {
	page.setLatencies(nil)
	page.addrModel.Unref()
	page.routeModel.Unref()
	page.fileModel.Unref()
	page.actions.Unref()
}

func (page *SelfPage) Bind(stackPage *adw.ViewStackPage) {
	page.stackPage = stackPage
	if page.ipn.init {
		stackPage.SetTitle(page.ipn.stackTitle)
	}
	stackPage.SetIconName("computer-symbolic")
	page.applyIncomingBadge()
}

func (page *SelfPage) Update(status tsutil.Status) bool {
	switch status := status.(type) {
	case *tsutil.IPNStatus:
		return page.UpdateIPN(status)
	case *tsutil.FileStatus:
		return page.UpdateFiles(status)
	default:
		return true
	}
}

func (page *SelfPage) UpdateIPN(status *tsutil.IPNStatus) bool {
	if !status.Online() {
		return false
	}
	self, ok := status.Self()
	if !ok {
		return true
	}

	c := &page.ipn
	sameSelf := c.init && self == page.peer
	samePrefs := c.init && status.Prefs == c.prefs
	page.peer = self

	page.updateExitNodeRow(status)
	page.switches[page.AdvertiseExitNodeRow].set(status.Prefs.AdvertisesExitNode())
	page.switches[page.AllowLANAccessRow].set(status.Prefs.ExitNodeAllowLANAccess())
	page.switches[page.AcceptRoutesRow].set(status.Prefs.RouteAll())
	page.switches[page.AcceptDNSRow].set(status.Prefs.CorpDNS())

	if !sameSelf {
		if stackTitle := peerName(self); !c.init || c.stackTitle != stackTitle {
			if page.stackPage != nil {
				page.stackPage.SetTitle(stackTitle)
			}
			c.stackTitle = stackTitle
		}
		if hostname := self.Hostinfo().Hostname(); !c.init || c.hostname != hostname {
			page.Page.SetTitle(hostname)
			c.hostname = hostname
		}
		if fqdn := self.Name(); !c.init || c.fqdn != fqdn {
			page.Page.SetDescription(fqdn)
			c.fqdn = fqdn
		}

		var addrs []netip.Addr
		if pa := self.Addresses(); pa.Len() > 0 {
			addrs = make([]netip.Addr, 0, pa.Len())
			for _, p := range pa.All() {
				addrs = append(addrs, p.Addr())
			}
		}
		page.addrModel.Set(addrs)
	}

	if !samePrefs {
		var routes []netip.Prefix
		if ar := status.Prefs.AdvertiseRoutes(); ar.Len() > 0 {
			routes = make([]netip.Prefix, 0, ar.Len())
			for _, r := range ar.All() {
				if r.Bits() != 0 {
					routes = append(routes, r)
				}
			}
		}
		page.routeModel.Set(routes)
		c.prefs = status.Prefs
	}

	c.init = true
	return true
}

func (page *SelfPage) UpdateFiles(status *tsutil.FileStatus) bool {
	page.fileModel.Set(status.Files)
	page.fileProf = status.Profile
	page.incomingFiles = len(status.Files)
	page.applyIncomingBadge()
	return true
}

func (page *SelfPage) applyIncomingBadge() {
	if page.stackPage == nil {
		return
	}
	page.stackPage.SetBadgeNumber(uint32(page.incomingFiles))
}

// setLatencies replaces the DERP latency rows. A netcheck only runs on
// request, so rebuilding them is cheaper than tracking which changed.
func (page *SelfPage) setLatencies(lats []xiter.Pair[string, time.Duration]) {
	for _, row := range page.latencyRows {
		page.DERPLatencies.Remove(&row.Widget)
		row.Unref()
	}
	page.latencyRows = page.latencyRows[:0]
	for _, lat := range lats {
		label := gtk.NewLabel(lat.V2.String())
		row := adw.NewActionRow()
		row.SetTitle(lat.V1)
		row.AddSuffix(&label.Widget)
		label.Unref()
		page.DERPLatencies.AddRow(&row.Widget)
		page.latencyRows = append(page.latencyRows, row)
	}
}

func (page *SelfPage) updateExitNodeRow(status *tsutil.IPNStatus) {
	page.exitNode = status.ExitNode()
	var subtitle string
	switch {
	case page.exitNode.Valid() && tsutil.IsMullvad(page.exitNode):
		subtitle = mullvadLongLocationName(page.exitNode.Hostinfo().Location())
	case page.exitNode.Valid():
		subtitle = peerName(page.exitNode)
	case status.Prefs.ExitNodeIP().IsValid():
		subtitle = status.Prefs.ExitNodeIP().String()
	case status.Prefs.AutoExitNode().IsSet():
		subtitle = locale.Get("Waiting for an exit node")
	case status.Prefs.ExitNodeID() != "":
		subtitle = locale.Get("Unavailable")
	default:
		subtitle = locale.Get("None")
	}

	c := &page.ipn
	if !c.exitNodeRowInit || c.exitNodeSubtitle != subtitle {
		page.ExitNodeRow.SetSubtitle(subtitle)
		c.exitNodeSubtitle = subtitle
	}

	// Sharee nodes have no page to go to.
	activatable := page.exitNode.Valid() && !tsutil.IsShareeNode(page.exitNode)
	if !c.exitNodeRowInit || c.exitNodeActive != activatable {
		page.ExitNodeRow.SetActivatable(activatable)
		page.ExitNodeIcon.SetVisible(activatable)
		c.exitNodeActive = activatable
	}
	c.exitNodeRowInit = true
}

func (page *SelfPage) showExitNode() {
	if !page.exitNode.Valid() || page.app.win == nil {
		return
	}
	if tsutil.IsMullvad(page.exitNode) {
		page.app.win.ShowMullvadNode(page.exitNode.StableID())
		return
	}
	page.app.win.ShowPage(string(page.exitNode.StableID()))
}
