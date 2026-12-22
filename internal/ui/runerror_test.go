package ui

import (
	"cmp"
	"context"
	"errors"
	"html"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/tsutil"
	"github.com/stretchr/testify/require"
)

func TestConnErrorMessage(t *testing.T) {
	err := errors.New("access denied: <prefs>")

	heading, body := connErrorMessage("Failed", err, false)
	require.Equal(t, "Failed", heading)
	require.Equal(t, err.Error(), body)

	heading, body = connErrorMessage("Failed", err, true)
	require.Equal(t, "Restart Trayscale", heading)
	require.NotContains(t, body, err.Error())
}

// TestShowRunError checks that a failure to start or stop Tailscale
// opens a dialog with the error in the window, however it was started,
// and that quitting doesn't.
func TestShowRunError(t *testing.T) {
	requireGTK(t)

	tests := []struct {
		name string
		run  func(a *App)
		body string // "" if there should be no dialog
		// heading is "Failed to start or stop Tailscale" if empty.
		heading string
	}{
		{"quitting", func(a *App) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			a.showRunError(ctx, context.Canceled)
		}, "", ""},
		{"canceled operation", func(a *App) { a.showRunError(t.Context(), context.Canceled) }, "context canceled", ""},
		{"markup", func(a *App) { a.showRunError(t.Context(), errors.New("denied: <b> & 'c'")) }, "denied: <b> & 'c'", ""},
		// The bus never runs, so these fail once the context's deadline
		// passes, without reaching a real tailscaled.
		{"tray", func(a *App) { a.toggleConn(expiring(t)) }, "context deadline exceeded", ""},
		{"switch", func(a *App) { a.win.setStatus(expiring(t), true) }, "context deadline exceeded", ""},
		{"login", func(a *App) { a.login(expiring(t)) }, "context deadline exceeded", "Failed to start login"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &App{app: newTestApp(t, "run-error"), bus: new(tsutil.Bus), profiles: new(tsutil.Profiles)}
			a.win = NewMainWindow(a)
			defer func() {
				a.win.MainWindow.Destroy()
				a.win.Widget().Unref()
			}()
			a.win.MainWindow.Present()

			tt.run(a)
			if tt.body == "" {
				iterateFor(50 * time.Millisecond)
				require.Nil(t, a.win.MainWindow.GetVisibleDialog())
				return
			}

			var visible *adw.Dialog
			iterateUntil(t, func() bool {
				visible = a.win.MainWindow.GetVisibleDialog()
				return visible != nil
			})
			defer visible.Unref()
			dialog := gutil.MustCast[adw.AlertDialog](visible, adw.AlertDialogGLibType())
			require.Equal(t, cmp.Or(tt.heading, "Failed to start or stop Tailscale"), dialog.GetHeading())
			require.True(t, dialog.GetBodyUseMarkup())
			require.Equal(t, tt.body, html.UnescapeString(dialog.GetBody()))
			require.NotContains(t, dialog.GetBody(), "<")
		})
	}
}

// expiring returns a context whose deadline passes soon.
func expiring(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}
