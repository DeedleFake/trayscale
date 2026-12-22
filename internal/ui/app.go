package ui

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"
	"unsafe"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gdk"
	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/autosave"
	"deedles.dev/trayscale/internal/giofs"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/metadata"
	"deedles.dev/trayscale/internal/tray"
	"deedles.dev/trayscale/internal/tsutil"
	"github.com/inhies/go-bytesize"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

//go:embed app.css
var appCSS string

// App is the main type for the app, containing all of the state
// necessary to run it.
type App struct {
	bus      *tsutil.Bus
	files    *tsutil.Files
	profiles *tsutil.Profiles
	online   bool
	hold     switchHold

	app           *adw.Application
	win           *MainWindow
	settings      *gio.Settings
	tray          *tray.Tray
	activeProfile ipn.ProfileID

	// The latest statuses, for what opens after they arrive. Only
	// update sets them.
	ipn           *tsutil.IPNStatus
	engine        *tsutil.EngineStatus
	profileStatus *tsutil.ProfileStatus

	spinnum        int
	operatorCheck  bool
	waiting       *tsutil.FileStatus
	pending       pendingDeletes
	lastExitNodes *lastExitNodes
	autoSave      autoSaveState
}

func (a *App) clip(text string) {
	display := gdk.DisplayGetDefault()
	defer display.Unref()
	clipboard := display.GetClipboard()
	defer clipboard.Unref()
	clipboard.SetText(text)
}

// enabledExitNode returns the exit node now in use, or the zero
// NodeView if it can't be found. s is a status read before the exit
// node was enabled, or nil to read the latest one.
func (a *App) enabledExitNode(ctx context.Context, s *tsutil.IPNStatus) tailcfg.NodeView {
	prefs, err := tsutil.Prefs(ctx)
	if err != nil {
		return tailcfg.NodeView{}
	}
	if s == nil {
		s, err = a.getIPN(ctx)
		if err != nil {
			return tailcfg.NodeView{}
		}
	}
	return s.Peers[prefs.ExitNodeID]
}

// previousExitNodeFallbackNotice says that turning exit node use on
// with Previous used a recommended exit node, because Tailscale had no
// previous exit node remembered.
func previousExitNodeFallbackNotice(node tailcfg.NodeView) string {
	if node.Valid() {
		return locale.Get("No previous exit node was remembered, so Trayscale used the recommended exit node %v", peerName(node))
	}
	return locale.Get("No previous exit node was remembered, so Trayscale used a recommended exit node")
}

// notify shows a notification, replacing the previous one.
func (a *App) notify(title, body string) {
	a.notifyAs("tailscale-status", title, body)
}

// notifyAs is like notify, but only replaces a previous notification
// with the same id.
func (a *App) notifyAs(id, title, body string) {
	// SendNotification requires a registered application.
	if !a.app.GetIsRegistered() {
		return
	}

	n := gio.NewNotification(title)
	defer n.Unref()
	n.SetBody(body)
	if icon, err := gio.IconNewForString(metadata.AppID); gutil.Err(err) == nil && icon != nil {
		n.SetIcon(icon)
		gutil.Obj(icon).Unref()
	}

	a.app.SendNotification(id, n)
}

func (a *App) spin() {
	gutil.IdleAdd(func() {
		a.spinnum++
		if a.win != nil {
			a.win.WorkSpinner.SetVisible(a.spinnum > 0)
		}
	})
}

func (a *App) stopSpin() {
	gutil.IdleAdd(func() {
		a.spinnum--
		if a.win != nil {
			a.win.WorkSpinner.SetVisible(a.spinnum > 0)
		}
	})
}

func (a *App) showOperatorDialog() {
	Info{
		Heading: locale.Get("User is not Tailscale Operator"),
		Body:    locale.Get("Some functionality may not work as expected. To resolve, run the following command in a terminal:"),
		Extra: func() *gtk.Widget {
			const command = "sudo tailscale set --operator=$USER"
			w := gtk.NewLabel(command)
			w.AddCssClass("code")
			w.AddCssClass("monospace")
			w.AddCssClass("frame")
			w.SetSelectable(true)
			return &w.Widget
		},
	}.Show(a, nil)
}

func (a *App) update(status tsutil.Status) {
	switch status := status.(type) {
	case *tsutil.IPNStatus:
		wasHeld := a.hold.active()
		hold, start, gen := a.hold.offer(a.online, status)
		if hold {
			a.waiting = nil
			if start {
				a.setSwitching(true)
				gutil.TimeoutAdd(switchTimeout, func() {
					if s := a.hold.expire(gen); s != nil {
						a.showIPN(s)
						a.setSwitching(false)
					}
				})
			}
			return
		}
		a.showIPN(status)
		if wasHeld {
			a.setSwitching(false)
		}

	case *tsutil.EngineStatus:
		// tailscaled sends engine status every 2 seconds in any state,
		// but there are no peers to describe while offline.
		if !a.online {
			return
		}
		a.engine = status
		// During a hold, the window still shows the old profile, which
		// the new one's engine status doesn't describe.
		if a.win != nil && !a.hold.active() {
			a.win.Update(status)
		}

	case *tsutil.FileStatus:
		enabled, dir := a.autoSaveSettings()
		autoSaveOn := autosave.Enabled(enabled, dir)

		// Auto-save handles the files right away, so there's nothing
		// to tell.
		if !autoSaveOn {
			for _, file := range status.Files {
				if slices.Contains(status.Arrived, file.Name) {
					body := fmt.Sprintf("%v (%v)", file.Name, bytesize.ByteSize(file.Size))
					a.notify(locale.Get("New Incoming File"), body)
				}
			}
		}
		if !a.online {
			return
		}
		a.waiting = status
		a.retryPendingDeletes(status)
		a.maybeAutoSaveFiles()

		if a.win != nil && !a.hold.active() {
			a.win.Update(status)
		}

	case *tsutil.ProfileStatus:
		prevProfile := a.activeProfile
		a.profileStatus = status
		a.activeProfile = status.Profile.ID
		a.lastExitNodes.setActive(status.Profile.ID)
		a.pending.prune(status.Profiles)
		a.lastExitNodes.prune(status.Profiles)
		if a.online && a.ipn != nil && a.ipn.Prefs.Valid() {
			a.lastExitNodes.record(status.Profile.ID, a.ipn.Prefs.ExitNodeID())
		}
		if prevProfile != "" && prevProfile != status.Profile.ID && a.waiting != nil && a.waiting.Profile != status.Profile.ID {
			a.waiting = nil
			if a.win != nil && !a.hold.active() {
				a.win.Update(&tsutil.FileStatus{})
			}
		}
		if a.tray != nil {
			a.tray.SetProfiles(status)
			a.tray.SetActiveProfile(status.Profile.ID)
		}

		if a.win != nil {
			a.win.Update(status)
		}
	}
}

// switchTimeout is how long a profile switch can hold the last
// connected status before the status that tailscaled reports shows.
const switchTimeout = 5 * time.Second

// setSwitching disables the window and the tray menu while a profile
// switch is held, and enables them again after.
func (a *App) setSwitching(on bool) {
	a.tray.SetSwitching(on)
	if a.win != nil {
		a.win.SetSwitching(on)
		if !on {
			a.syncWindow()
		}
	}
	a.syncActions()
}

// syncWindow shows the latest engine status and waiting files in the
// window, which update holds back from it during a profile switch.
// A nil a.waiting still updates the file list, so rows from the
// previous profile don't stay after a switch hold.
func (a *App) syncWindow() {
	if a.engine != nil {
		a.win.Update(a.engine)
	}
	if a.waiting != nil {
		a.win.Update(a.waiting)
	} else {
		a.win.Update(&tsutil.FileStatus{})
	}
}

// syncActions enables the app actions that act on Tailscale's state
// only while it's online and no profile switch is held, as the state
// they would act on is stale during a hold. It's the only place that
// enables them.
func (a *App) syncActions() {
	usable := a.online && !a.hold.active()
	a.withAction("use_exit_node", func(action *gio.SimpleAction) {
		action.SetEnabled(usable)
		if a.ipn != nil {
			action.SetState(glib.NewVariantBoolean(a.ipn.ExitNodeActive()))
		}
	})
	a.withAction("search-peers", func(action *gio.SimpleAction) {
		action.SetEnabled(!a.hold.active())
	})
}

// withAction calls f with the app's action named name, if there is
// one.
func (a *App) withAction(name string, f func(*gio.SimpleAction)) {
	// LookupAction ref-sinks a transfer-none result. Drop that ref.
	action := a.app.LookupAction(name)
	if action == nil {
		return
	}
	defer gutil.Obj(action).Unref()
	if action, ok := gutil.Cast[gio.SimpleAction](action, gio.SimpleActionGLibType()); ok {
		f(action)
	}
}

// showIPN shows status everywhere, notifying if that connects or
// disconnects.
func (a *App) showIPN(status *tsutil.IPNStatus) {
	prev := a.ipn
	a.ipn = status
	online := status.Online()
	identityChanged := !status.SameIdentity(prev)
	if a.online != online {
		a.online = online

		body := locale.Get("Tailscale is not connected.")
		if online {
			body = locale.Get("Tailscale is connected.")
		}
		a.notify(locale.Get("Tailscale Status"), body) // TODO: Notify on startup if not connected?
	}

	a.syncActions()

	if online && !a.operatorCheck {
		a.operatorCheck = true
		if !status.OperatorIsCurrent() {
			a.showOperatorDialog()
		}
	}

	if !online || identityChanged {
		// Neither applies once Tailscale reconnects or switches profiles.
		a.waiting = nil
		a.engine = nil
	}
	if online && status.Prefs.Valid() {
		a.lastExitNodes.record(a.activeProfile, status.Prefs.ExitNodeID())
	}

	a.tray.Update(status)

	if a.win != nil {
		a.win.Update(status)
		if online && identityChanged {
			a.win.Update(&tsutil.FileStatus{})
		}
	}
}

func addHideWindowOption(app interface{ GoPointer() uintptr }) {
	gutil.ApplicationAddMainOption(app, "hide-window", 0, glib.GOptionFlagNoneValue, glib.GOptionArgNoneValue, locale.Get("Hide window on initial start"))
}

func (a *App) init(ctx context.Context) {
	gtk.Init()

	a.app = adw.NewApplication(metadata.AppID, gio.GApplicationHandlesOpenValue)

	css := gtk.NewCssProvider()
	css.LoadFromString(appCSS)
	display := gdk.DisplayGetDefault()
	gtk.StyleContextAddProviderForDisplay(display, css, uint32(gtk.STYLE_PROVIDER_PRIORITY_APPLICATION))
	css.Unref()

	theme := gtk.IconThemeGetForDisplay(display) // Kept for the app's lifetime.
	display.Unref()
	gutil.Connect(theme, theme.ConnectChanged, func(gtk.IconTheme) {
		if a.win == nil {
			return
		}
		for _, page := range a.win.pages {
			if page, ok := page.(*PeerPage); ok {
				page.updateIcon()
			}
		}
	})

	var hideWindow bool
	addHideWindowOption(a.app)
	gutil.Connect(a.app, a.app.ConnectHandleLocalOptions, func(_ gio.Application, options uintptr) int32 {
		if gutil.Ptr[glib.VariantDict](options).Contains("hide-window") {
			hideWindow = true
		}

		return -1
	})

	gutil.Connect(a.app, a.app.ConnectOpen, func(_ gio.Application, files uintptr, n int32, hint string) {
		a.onAppOpen(ctx, fileArray(files, n))
	})

	gutil.Connect(a.app, a.app.ConnectStartup, func(gio.Application) {
		a.app.Hold()
		// Not in onAppActivate, as connecting from the tray menu can
		// need it before the window has ever been opened.
		a.addAction(gio.NewSimpleAction("login", nil), func(*glib.Variant) { a.login(ctx) })
	})

	gutil.Connect(a.app, a.app.ConnectActivate, func(gio.Application) {
		if hideWindow {
			hideWindow = false
			return
		}
		a.onAppActivate(ctx)
	})
}

// fileArray copies a C array of n GFile pointers, as passed to
// GApplication::open, taking a reference to each. The caller releases
// them with unrefFiles.
func fileArray(p uintptr, n int32) []*gio.FileBase {
	ptrs := unsafe.Slice(*(**uintptr)(unsafe.Pointer(&p)), n)
	files := make([]*gio.FileBase, 0, n)
	for _, ptr := range ptrs {
		f := &gio.FileBase{Ptr: ptr}
		gutil.Obj(f).Ref()
		files = append(files, f)
	}
	return files
}

func unrefFiles(files []*gio.FileBase) {
	for _, f := range files {
		gutil.Obj(f).Unref()
	}
}

// getIPN returns the latest status, or ctx's error if there's none
// before ctx is done, as when tailscaled has been down since launch.
func (a *App) getIPN(ctx context.Context) (*tsutil.IPNStatus, error) {
	return a.bus.Latest(ctx)
}

// setRunning starts Tailscale if up is true and stops it otherwise,
// offering to log in instead if starting needs it. It reports whether
// it tried. The result arrives as a status update. Callers show errors
// with showRunError. It blocks, so don't call it from the main thread.
func (a *App) setRunning(ctx context.Context, up bool) (bool, error) {
	if up {
		status, err := a.getIPN(ctx)
		if err != nil {
			return false, err
		}
		if status.NeedsAuth() {
			gutil.IdleAdd(func() {
				Confirmation{
					Heading: locale.Get("Login Required"),
					Body:    locale.Get("Open a browser to authenticate with Tailscale?"),
					Accept:  locale.Get("_Open Browser"),
					Reject:  locale.Get("_Cancel"),
				}.Show(a, func(accept bool) {
					if accept {
						a.app.ActivateAction("login", nil)
					}
				})
			})
			return false, nil
		}
	}

	return true, a.bus.SetRunning(ctx, up)
}

// showRunError is showConnError for an error from starting or stopping
// Tailscale.
func (a *App) showRunError(ctx context.Context, err error) {
	a.showConnError(ctx, locale.Get("Failed to start or stop Tailscale"), err)
}

// showConnError logs err and tells the user what went wrong: in a dialog if the
// window is open, or else in a notification, as the tray menu works
// without the window. It shows nothing once ctx, which is the app's and
// not the operation's, is canceled. It's safe to call from any thread.
func (a *App) showConnError(ctx context.Context, failed string, err error) {
	orphaned := tsutil.SocketOrphaned()
	slog.Error("Tailscale connection", "failed", failed, "err", err, "orphaned", orphaned)
	if errors.Is(ctx.Err(), context.Canceled) {
		// Trayscale is quitting.
		return
	}

	heading, body := connErrorMessage(failed, err, orphaned)
	gutil.IdleAdd(func() {
		if a.win == nil {
			// Its own ID, so that the disconnect that often comes with
			// the error doesn't replace it.
			a.notifyAs("tailscale-error", heading, body)
			return
		}
		Info{Heading: heading, Body: html.EscapeString(body)}.Show(a, nil)
	})
}

// connErrorMessage returns what to tell the user about err. failed says
// what it stopped, and orphaned is the result of
// [tsutil.SocketOrphaned].
func connErrorMessage(failed string, err error, orphaned bool) (heading, body string) {
	if orphaned {
		return locale.Get("Restart Trayscale"),
			locale.Get("Trayscale lost access to Tailscale, possibly because Tailscale was updated or restarted. Make sure that Tailscale is running, then quit Trayscale and open it again.")
	}
	return failed, err.Error()
}

// toast shows msg in the main window, if it's open. It's safe to call
// from any thread.
func (a *App) toast(msg string) {
	gutil.IdleAdd(func() {
		if a.win != nil {
			a.win.Toast(msg)
		}
	})
}

// toggleConn starts Tailscale if it's offline and stops it otherwise.
// It doesn't block, so it's safe to call from any thread.
func (a *App) toggleConn(appCtx context.Context) {
	go func() {
		ctx, cancel := context.WithTimeout(appCtx, 30*time.Second)
		defer cancel()

		err := func() error {
			status, err := a.getIPN(ctx)
			if err != nil {
				return err
			}
			_, err = a.setRunning(ctx, !status.Online())
			return err
		}()
		if err != nil {
			a.showRunError(appCtx, err)
		}
	}()
}

// onAppOpen offers to send files opened with Trayscale. It doesn't
// block, as the open signal can come before the bus has a status, such
// as when launching with files, or during a profile switch.
func (a *App) onAppOpen(ctx context.Context, files []*gio.FileBase) {
	a.openFiles(ctx, files, a.bus.Online)
}

// openFiles waits off the main thread for online to return a status
// and then offers to send files to the peers in it. It releases files
// once it's done with them, telling the user if it gave up.
func (a *App) openFiles(ctx context.Context, files []*gio.FileBase, online func(context.Context) (*tsutil.IPNStatus, error)) {
	go func() {
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		s, err := online(wait)
		gutil.IdleAdd(func() {
			if err != nil {
				slog.Error("send opened files", "err", err)
				unrefFiles(files)
				a.notify(locale.Get("Taildrop"), locale.Get("Tailscale is not connected."))
				return
			}
			a.showSendFiles(ctx, s, files)
		})
	}()
}

// showSendFiles asks which peer in s to send files to and sends them.
func (a *App) showSendFiles(ctx context.Context, s *tsutil.IPNStatus, files []*gio.FileBase) {
	type selectOption = SelectOption[tailcfg.NodeView]

	options := func(yield func(selectOption) bool) {
		for _, peer := range s.Peers {
			if !s.FileTargets.Contains(peer.StableID()) || tsutil.IsMullvad(peer) || tsutil.IsShareeNode(peer) {
				continue
			}

			option := selectOption{
				Title: peer.DisplayName(true),
				Value: peer,
			}
			if !yield(option) {
				return
			}
		}
	}

	Select[tailcfg.NodeView]{
		Heading: locale.Get("Send file(s) to..."),
		Options: slices.SortedFunc(options, func(o1, o2 selectOption) int {
			return cmp.Compare(o1.Title, o2.Title)
		}),
	}.Show(a, func(options []selectOption) {
		var wg sync.WaitGroup
		for _, option := range options {
			a.notify(locale.Get("Taildrop"), locale.Get("Sending %v file(s) to %v...", len(files), option.Title))
			for _, file := range files {
				wg.Go(func() { a.pushFile(ctx, option.Value.StableID(), file) })
			}
		}
		go func() {
			wg.Wait()
			gutil.IdleAdd(func() { unrefFiles(files) })
		}()
	})
}

// addAction adds an action to the app, connecting activate if it's
// not nil, and drops the caller's reference.
func (a *App) addAction(action *gio.SimpleAction, activate func(param *glib.Variant)) {
	if activate != nil {
		gutil.Connect(action, action.ConnectActivate, func(_ gio.SimpleAction, p uintptr) {
			var param *glib.Variant
			if p != 0 {
				param = gutil.Ptr[glib.Variant](p)
			}
			activate(param)
		})
	}
	a.app.AddAction(action)
	action.Unref()
}

func (a *App) onAppActivate(ctx context.Context) {
	if a.win != nil {
		// Presenting may not make it the active window, as on Wayland,
		// so this doesn't count on onWindowActive.
		a.profiles.Refresh()
		a.win.MainWindow.Present()
		return
	}

	useExitNodeAction := gio.NewSimpleActionStateful("use_exit_node", nil, glib.NewVariantBoolean(false))
	gutil.Connect(useExitNodeAction, useExitNodeAction.ConnectChangeState, func(_ gio.SimpleAction, state uintptr) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		s := gutil.Ptr[glib.Variant](state).GetBoolean()
		recommendedForPrevious, err := tsutil.SetUseExitNode(ctx, s, a.exitNodeSelection(), a.lastExitNodes.current(a.ipn))
		if err != nil {
			slog.Error("failed to set exit node state", "state", s, "err", err)
			if a.win != nil {
				a.win.Toast(locale.Get("Failed to toggle exit node"))
			}
			return
		}
		if recommendedForPrevious && a.win != nil {
			a.win.Toast(previousExitNodeFallbackNotice(a.enabledExitNode(ctx, nil)))
		}
	})
	useExitNodeAction.SetEnabled(false)
	a.addAction(useExitNodeAction, nil)

	if a.settings != nil {
		action := a.settings.CreateAction("show-offline-peers")
		a.app.AddAction(action)
		gutil.Obj(action).Unref()
	} else {
		showOffline := gio.NewSimpleActionStateful("show-offline-peers", nil, glib.NewVariantBoolean(true))
		gutil.Connect(showOffline, showOffline.ConnectChangeState, func(action gio.SimpleAction, state uintptr) {
			v := gutil.Ptr[glib.Variant](state)
			action.SetState(v)
			if a.win != nil {
				a.win.SetShowOffline(v.GetBoolean())
			}
		})
		a.addAction(showOffline, nil)
	}

	a.addAction(gio.NewSimpleAction("change_control_server", nil), func(*glib.Variant) { a.showChangeControlServer(ctx) })
	a.addAction(gio.NewSimpleAction("preferences", nil), func(*glib.Variant) { a.showPreferences() })
	a.addAction(gio.NewSimpleAction("admin_dashboard", nil), func(*glib.Variant) { a.launchURI(tsutil.AdminDashboardURL) })
	a.addAction(gio.NewSimpleAction("about", nil), func(*glib.Variant) { a.showAbout() })
	a.addAction(gio.NewSimpleAction("quit", nil), func(*glib.Variant) { a.Quit() })
	a.app.SetAccelsForAction("app.quit", []string{"<Ctrl>q"})

	a.addAction(gio.NewSimpleAction("search-peers", nil), func(*glib.Variant) {
		if a.win != nil {
			a.win.OpenPeerSearch()
		}
	})
	a.app.SetAccelsForAction("app.search-peers", []string{"<Ctrl>f"})

	a.win = NewMainWindow(a)
	a.win.WorkSpinner.SetVisible(a.spinnum > 0)
	gutil.Connect(a.win.MainWindow, a.win.MainWindow.ConnectCloseRequest, func(gtk.Window) bool {
		win := a.win
		a.win = nil
		// The window is destroyed after this returns; drop ours once
		// the main loop is idle.
		gutil.IdleAdd(win.Widget().Unref)
		return false
	})

	// Nothing reports some changes made outside of Trayscale, such as
	// deleting a profile that isn't the current one.
	a.files.Refresh()
	a.profiles.Refresh()
	a.win.MainWindow.Present()
	if a.ipn != nil {
		a.showIPN(a.ipn)
	}
	a.win.SetSwitching(a.hold.active())
	if !a.hold.active() {
		a.syncWindow()
	}
}

// login starts an interactive login and opens the login URL. It
// doesn't block, so it's safe to call from any thread.
func (a *App) login(appCtx context.Context) {
	go func() {
		ctx, cancel := context.WithTimeout(appCtx, 10*time.Second)
		defer cancel()

		status, err := a.getIPN(ctx)
		if err != nil {
			a.showConnError(appCtx, locale.Get("Failed to start login"), err)
			return
		}
		if !status.OperatorIsCurrent() {
			gutil.IdleAdd(a.showOperatorDialog)
			return
		}

		url, err := a.bus.WaitBrowseURL(ctx, tsutil.StartLogin)
		if err != nil {
			a.showConnError(appCtx, locale.Get("Failed to start login"), err)
			return
		}
		gutil.IdleAdd(func() { a.launchURI(url) })
	}()
}

// launchURI opens uri with the default handler.
func (a *App) launchURI(uri string) {
	l := gtk.NewUriLauncher(uri)
	l.Launch(a.window(), nil, nil, 0)
	l.Unref()
}

func (a *App) initTray(ctx context.Context) {
	if a.tray != nil {
		a.startTray()
		return
	}

	a.tray = &tray.Tray{
		OnShow: func() {
			gutil.IdleAdd(func() {
				if a.app != nil {
					a.app.Activate()
				}
			})
		},

		OnConnToggle: func() { a.toggleConn(ctx) },

		OnExitToggle: func() {
			sel := a.exitNodeSelection()
			go func() {
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()

				s, err := a.getIPN(ctx)
				if err != nil {
					slog.Error("toggle exit node from tray", "err", err)
					return
				}
				toggle := !s.ExitNodeActive()
				recommendedForPrevious, err := tsutil.SetUseExitNode(ctx, toggle, sel, a.lastExitNodes.current(s))
				var node tailcfg.NodeView
				if err == nil && toggle {
					node = a.enabledExitNode(ctx, s)
				}
				gutil.IdleAdd(func() {
					if err != nil {
						a.notify(locale.Get("Toggle exit node"), err.Error())
						slog.Error("toggle exit node from tray", "err", err)
						return
					}

					if toggle {
						msg := locale.Get("Enabled")
						if node.Valid() {
							msg = locale.Get("Enabled: %v", peerName(node))
						}
						if recommendedForPrevious {
							msg = previousExitNodeFallbackNotice(node)
						}
						a.notify(locale.Get("Exit node"), msg)
						return
					}
					a.notify(locale.Get("Exit node"), locale.Get("Disabled"))
				})
			}()
		},

		OnSelfNode: func() {
			go func() {
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()

				s, err := a.getIPN(ctx)
				if err != nil {
					return
				}
				addr := s.SelfAddr()
				if !addr.IsValid() {
					return
				}
				gutil.IdleAdd(func() {
					a.clip(addr.String())
					if a.win != nil {
						a.notify(locale.Get("Trayscale"), locale.Get("Copied address to clipboard"))
					}
				})
			}()
		},

		OnProfileSwitch: func(id ipn.ProfileID) {
			gutil.IdleAdd(func() {
				if a.tray == nil || id == a.activeProfile {
					return
				}

				go func() {
					ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
					defer cancel()

					err := a.profiles.Switch(ctx, id)
					if err != nil {
						slog.Error("switch profile from tray", "err", err)
						gutil.IdleAdd(func() {
							a.notify(locale.Get("Switch account"), err.Error())
						})
					}
				}()
			})
		},

		OnAccountsOpen: func() { a.profiles.Refresh() },

		OnQuit: func() {
			a.Quit()
		},
	}

	a.startTray()
}

// startTray shows the tray icon with the latest statuses, if there
// are any yet, and update fills in the rest.
func (a *App) startTray() {
	err := a.tray.Start(a.profileStatus)
	if err != nil {
		slog.Error("failed to start tray icon", "err", err)
		return
	}
	if a.ipn != nil {
		a.tray.Update(a.ipn)
	}
	a.tray.SetSwitching(a.hold.active())
}

// Quit exits the app completely, causing Run to return. It may be
// called from any goroutine.
func (a *App) Quit() {
	gutil.IdleAdd(func() {
		a.tray.Close()
		a.app.Quit()
	})
}

// Run runs the app, initializing everything and then entering the
// main loop. It will return if either ctx is cancelled or Quit is
// called.
func (a *App) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	a.init(ctx)
	stop := context.AfterFunc(ctx, a.Quit)
	defer func() {
		// Stop before freeing the app so that the deferred cancel can't
		// quit it afterwards.
		stop()
		a.app.Unref()
	}()

	c, release := giofs.Cancellable(ctx)
	_, err := a.app.Register(c)
	release()
	if err = gutil.Err(err); err != nil {
		slog.Error("register application", "err", err)
		return
	}

	if a.app.GetIsRemote() {
		// Forward this invocation without starting another bus or tray.
		a.app.Run(int32(len(os.Args)), os.Args)
		return
	}

	a.initSettings(ctx)
	a.pending = loadPendingDeletes(pendingDeletesPath())
	a.lastExitNodes = loadLastExitNodes(lastExitNodesPath())

	update := func(s tsutil.Status) { gutil.IdleAdd(func() { a.update(s) }) }
	a.bus = &tsutil.Bus{
		New:       func(s *tsutil.IPNStatus) { update(s) },
		NewEngine: func(s *tsutil.EngineStatus) { update(s) },
	}
	a.files = &tsutil.Files{Bus: a.bus, New: func(s *tsutil.FileStatus) { update(s) }}
	a.profiles = &tsutil.Profiles{Bus: a.bus, New: func(s *tsutil.ProfileStatus) { update(s) }}
	go a.bus.Run(ctx)
	go a.files.Run(ctx)
	go a.profiles.Run(ctx)

	a.app.Run(int32(len(os.Args)), os.Args)
}
