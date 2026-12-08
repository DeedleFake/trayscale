package ui

import (
	"context"
	_ "embed"
	"log/slog"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gobject/types"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gobj"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/listmodels"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

//go:embed peerpage.ui
var peerPageXML string

var peerPageClass = gobj.Widget[PeerPage](gobj.WidgetSpec{
	Name:     "TrayscalePeerPage",
	Parent:   adw.BinGLibType,
	Template: peerPageXML,
})

type peerIPNCache struct {
	init           bool
	sendFile       bool
	online         bool
	exitNodeOption bool
	exitNode       bool
	stackTitle     string
	hostname       string
	fqdn           string
	created        time.Time
	lastSeen       time.Time
}

type peerEngineCache struct {
	init          bool
	rxBytes       int64
	txBytes       int64
	lastHandshake time.Time
}

type PeerPage struct {
	gobj.Base

	app       *App
	stackPage *adw.ViewStackPage
	peer      tailcfg.NodeView
	actions   *gio.SimpleActionGroup
	iconNames *[]string
	iconName  string

	Page                  *adw.StatusPage
	IPList                *gtk.ListBox
	AdvertisedRoutesGroup *adw.PreferencesGroup
	AdvertisedRoutesList  *gtk.ListBox
	MiscGroup             *adw.PreferencesGroup
	ExitNodeRow           *adw.SwitchRow
	OnlineRow             *adw.ActionRow
	Online                *gtk.Image
	LastSeenRow           *adw.ActionRow
	LastSeen              *gtk.Label
	CreatedRow            *adw.ActionRow
	Created               *gtk.Label
	LastHandshakeRow      *adw.ActionRow
	LastHandshake         *gtk.Label
	RxBytesRow            *adw.ActionRow
	RxBytes               *gtk.Label
	TxBytesRow            *adw.ActionRow
	TxBytes               *gtk.Label
	DropTarget            *gtk.DropTarget

	sendFileAction *gio.SimpleAction
	exitSwitch     cachedSwitch

	addrModel  *gobj.List[netip.Addr]
	routeModel *gobj.List[netip.Prefix]

	ipn    peerIPNCache
	engine peerEngineCache
}

func NewPeerPage(a *App, status *tsutil.IPNStatus, peer tailcfg.NodeView) *PeerPage {
	page := peerPageClass.New()
	page.init(a, status, peer)
	return page
}

func (page *PeerPage) init(a *App, status *tsutil.IPNStatus, peer tailcfg.NodeView) {
	page.app = a
	page.peer = peer

	page.actions = gio.NewSimpleActionGroup()

	addPageAction(page.actions, gio.NewSimpleAction("copyFQDN", nil), func(*glib.Variant) {
		a.clip(strings.TrimSuffix(page.peer.Name(), "."))
		a.win.Toast(locale.Get("Copied FQDN to clipboard"))
	})

	sType := glib.NewVariantType("s")
	page.sendFileAction = gio.NewSimpleAction("sendFile", sType)
	sType.Free()
	page.sendFileAction.Ref() // page.sendFileAction keeps one.
	addPageAction(page.actions, page.sendFileAction, func(p *glib.Variant) {
		dialog := gtk.NewFileDialog()
		defer dialog.Unref() // The operation keeps it alive.
		dialog.SetModal(true)

		mode := p.GetString(nil)
		open, finish := dialog.OpenMultiple, dialog.OpenMultipleFinish
		if mode == "dir" {
			open, finish = dialog.SelectMultipleFolders, dialog.SelectMultipleFoldersFinish
		}

		dialog.SetTitle(locale.Get("Select %v(s) to send to %v", mode, page.peer.Hostinfo().Hostname()))

		open(&a.win.MainWindow.Window, nil, &gutil.AsyncCallback, gutil.Async(func(res *gio.AsyncResultBase) {
			files, err := finish(res)
			if err = gutil.Err(err); err != nil || files == nil {
				if !gutil.ErrHasCode(err, int(gtk.DialogErrorDismissedValue)) {
					slog.Error("open files", "err", err)
				}
				return
			}
			defer gutil.Obj(files).Unref()

			for _, obj := range listmodels.Objects(files) {
				a.goPushFile(page.peer.StableID(), obj)
			}
		}))
	})

	page.DropTarget.Ref() // AddController takes over a reference; the template keeps its own.
	page.Page.AddController(&page.DropTarget.EventController)
	page.DropTarget.SetGtypes([]types.GType{gio.FileGLibType()}, 1)
	gutil.Connect(page.DropTarget, page.DropTarget.ConnectDrop, func(_ gtk.DropTarget, val uintptr, x, y float64) bool {
		obj := gutil.Ptr[gobject.Value](val).GetObject()
		if obj == nil {
			return true
		}
		defer obj.Unref()
		if !gutil.IsA(obj, gio.FileGLibType()) {
			return true
		}
		a.goPushFile(page.peer.StableID(), obj)
		return true
	})

	page.addrModel = gobj.NewList(netip.Addr.Compare)
	gobj.BindListBox(page.IPList, page.addrModel, func(addr netip.Addr) *gtk.Widget {
		return a.copyRow(addr.String())
	})
	setPlaceholder(page.IPList, locale.Get("No addresses."))

	page.routeModel = gobj.NewList(netip.Prefix.Compare)
	gobj.BindListBox(page.AdvertisedRoutesList, page.routeModel, func(route netip.Prefix) *gtk.Widget {
		row := routeActionRow(route)
		return &row.Widget
	})
	setPlaceholder(page.AdvertisedRoutesList, locale.Get("No advertised routes."))

	sw := rowSwitch(page.ExitNodeRow)
	page.exitSwitch = cachedSwitch{sw: sw}
	gutil.Connect(sw, sw.ConnectStateSet, func(_ gtk.Switch, s bool) bool {
		if s == sw.GetState() {
			return false
		}
		page.exitSwitch.synced = false

		if s {
			err := tsutil.AdvertiseExitNode(context.TODO(), false)
			if err != nil {
				slog.Error("disable exit node advertisement", "err", err)
				// Continue anyways.
			}
		}

		var err error
		if s {
			err = tsutil.ExitNode(context.TODO(), page.peer.StableID())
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
}

func (page *PeerPage) Actions() *gio.SimpleActionGroup {
	return page.actions
}

func (page *PeerPage) Dispose() {
	page.addrModel.Unref()
	page.routeModel.Unref()
	page.sendFileAction.Unref()
	page.actions.Unref()
}

func (page *PeerPage) Bind(stackPage *adw.ViewStackPage) {
	page.stackPage = stackPage
	if page.ipn.init {
		stackPage.SetTitle(page.ipn.stackTitle)
		stackPage.SetNeedsAttention(page.ipn.exitNode)
	}
	if page.iconName != "" {
		stackPage.SetIconName(page.iconName)
	} else {
		page.updateIcon()
	}
}

func (page *PeerPage) updateIcon() {
	if page.iconNames == nil {
		// Bind runs before the first Update.
		return
	}
	display := page.Page.GetDisplay()
	theme := gtk.IconThemeGetForDisplay(display)
	display.Unref()
	defer theme.Unref()
	page.iconName = gutil.FirstIconName(theme, *page.iconNames...)
	if page.stackPage != nil {
		page.stackPage.SetIconName(page.iconName)
	}
}

func (page *PeerPage) Update(s tsutil.Status) bool {
	switch s := s.(type) {
	case *tsutil.IPNStatus:
		return page.updateIPN(s)
	case *tsutil.EngineStatus:
		page.updateEngine(s)
	}
	return true
}

func (page *PeerPage) updateIPN(status *tsutil.IPNStatus) bool {
	if !status.Online() {
		return false
	}

	peer := status.Peers[page.peer.StableID()]
	if !peer.Valid() || tsutil.IsShareeNode(peer) {
		return false
	}

	c := &page.ipn
	samePeer := c.init && peer == page.peer
	page.peer = peer

	sendFile := status.FileTargets.Contains(peer.StableID())
	exitNode := peer == status.ExitNode()
	if samePeer && c.sendFile == sendFile && c.exitNode == exitNode && page.exitSwitch.synced {
		return true
	}

	if !c.init || c.sendFile != sendFile {
		page.sendFileAction.SetEnabled(sendFile)
		c.sendFile = sendFile
	}

	online := c.online
	exitNodeOption := c.exitNodeOption
	if !samePeer {
		online = peer.Online().Get()
		exitNodeOption = peerIsExitNodeOption(peer)
	}

	if iconNames := peerIconNames(online, exitNodeOption, exitNode); iconNames != page.iconNames {
		page.iconNames = iconNames
		page.updateIcon()
	}
	if !c.init || c.exitNode != exitNode {
		if page.stackPage != nil {
			page.stackPage.SetNeedsAttention(exitNode)
		}
		c.exitNode = exitNode
	}
	page.exitSwitch.set(exitNode)

	if !samePeer {
		if stackTitle := peerName(peer); !c.init || c.stackTitle != stackTitle {
			if page.stackPage != nil {
				page.stackPage.SetTitle(stackTitle)
			}
			c.stackTitle = stackTitle
		}
		if hostname := peer.Hostinfo().Hostname(); !c.init || c.hostname != hostname {
			page.Page.SetTitle(hostname)
			c.hostname = hostname
		}
		if fqdn := peer.Name(); !c.init || c.fqdn != fqdn {
			page.Page.SetDescription(fqdn)
			c.fqdn = fqdn
		}
		if !c.init || c.exitNodeOption != exitNodeOption {
			page.ExitNodeRow.SetVisible(exitNodeOption)
			c.exitNodeOption = exitNodeOption
		}
		if created := peer.Created(); !c.init || !c.created.Equal(created) {
			page.Created.SetText(formatTime(created))
			c.created = created
		}
		if lastSeen := peer.LastSeen().Get(); !c.init || !c.lastSeen.Equal(lastSeen) {
			page.LastSeen.SetText(formatTime(lastSeen))
			c.lastSeen = lastSeen
		}
		if !c.init || c.online != online {
			page.LastSeenRow.SetVisible(!online)
			page.Online.SetFromGicon(boolIcon(online))
			c.online = online
		}

		var addrs []netip.Addr
		if pa := peer.Addresses(); pa.Len() > 0 {
			addrs = make([]netip.Addr, 0, pa.Len())
			for _, p := range pa.All() {
				addrs = append(addrs, p.Addr())
			}
		}
		page.addrModel.Set(addrs)

		var routes []netip.Prefix
		if pr := peer.PrimaryRoutes(); pr.Len() > 0 {
			routes = make([]netip.Prefix, 0, pr.Len())
			for _, r := range pr.All() {
				if r.Bits() != 0 {
					routes = append(routes, r)
				}
			}
		}
		page.routeModel.Set(routes)
	}

	c.init = true
	return true
}

func (page *PeerPage) updateEngine(status *tsutil.EngineStatus) {
	peer := status.LivePeers[page.peer.Key()]
	c := &page.engine
	if !c.init || c.rxBytes != peer.RxBytes {
		page.RxBytes.SetText(strconv.FormatInt(peer.RxBytes, 10))
		c.rxBytes = peer.RxBytes
	}
	if !c.init || c.txBytes != peer.TxBytes {
		page.TxBytes.SetText(strconv.FormatInt(peer.TxBytes, 10))
		c.txBytes = peer.TxBytes
	}
	if !c.init || !c.lastHandshake.Equal(peer.LastHandshake) {
		page.LastHandshake.SetText(formatTime(peer.LastHandshake))
		c.lastHandshake = peer.LastHandshake
	}
	c.init = true
}

func peerName(peer tailcfg.NodeView) string {
	if !peer.Valid() {
		return ""
	}
	return peer.DisplayName(true)
}

func peerIsExitNodeOption(peer tailcfg.NodeView) bool {
	return peer.Valid() && tsaddr.ContainsExitRoutes(peer.AllowedIPs())
}

func peerIsOnline(peer tailcfg.NodeView) bool {
	return peer.Valid() && peer.Online().Get()
}

// Peer icon names in order of preference: the name Adwaita uses, then
// Breeze's if Adwaita's is missing there, then one that nearly every
// theme has.
var (
	offlineExitNodeIcons = []string{"security-low-symbolic"}
	onlineExitNodeIcons  = []string{"security-high-symbolic"}
	offlinePeerIcons     = []string{"network-offline-symbolic"}
	exitNodeOptionIcons  = []string{"network-vpn-symbolic", "channel-secure-symbolic"}
	onlinePeerIcons      = []string{"network-transmit-receive-symbolic", "network-wired-activated-symbolic", "network-server-symbolic"}
)

func peerIconNames(online, exitNodeOption, exitNode bool) *[]string {
	if exitNode {
		if !online {
			return &offlineExitNodeIcons
		}
		return &onlineExitNodeIcons
	}
	if !online {
		return &offlinePeerIcons
	}
	if exitNodeOption {
		return &exitNodeOptionIcons
	}
	return &onlinePeerIcons
}
