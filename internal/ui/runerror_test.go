package ui

import (
	"context"
	"errors"
	"testing"

	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/tsutil"
	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
)

func TestRunErrorMessage(t *testing.T) {
	err := errors.New("access denied: <prefs>")

	heading, body := runErrorMessage(err, false)
	require.Equal(t, "Failed to start or stop Tailscale", heading)
	require.Equal(t, err.Error(), body)

	heading, body = runErrorMessage(err, true)
	require.Equal(t, "Restart Trayscale", heading)
	require.NotContains(t, body, err.Error())
}

// TestShowRunError checks that a failure to start or stop Tailscale
// opens a dialog in the window, and that quitting doesn't.
func TestShowRunError(t *testing.T) {
	requireGTK(t)

	a := &App{app: newTestApp(t, "run-error"), bus: new(tsutil.Bus), profiles: new(tsutil.Profiles), operatorCheck: true}
	a.update(ipnStatus(ipn.Stopped, true))
	a.win = NewMainWindow(a)
	t.Cleanup(func() {
		a.win.MainWindow.Destroy()
		a.win.Dispose()
	})
	a.win.MainWindow.Present()

	flush := func() {
		var done bool
		gutil.IdleAdd(func() { done = true })
		iterateUntil(t, func() bool { return done })
	}

	quit, cancel := context.WithCancel(t.Context())
	cancel()
	a.showRunError(quit, context.Canceled)
	flush()
	require.Nil(t, a.win.MainWindow.GetVisibleDialog(), "dialog shown while quitting")

	a.showRunError(t.Context(), context.Canceled)
	flush()
	dialog := a.win.MainWindow.GetVisibleDialog()
	require.NotNil(t, dialog, "no dialog shown")
	defer dialog.Unref()
	require.Equal(t, "Failed to start or stop Tailscale", dialog.GetTitle())
}
