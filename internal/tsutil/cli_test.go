package tsutil

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"tailscale.com/cmd/tailscale/cli"
)

// TestRunCLIFatal checks that an error that the Tailscale CLI considers
// fatal is returned instead of exiting the process.
func TestRunCLIFatal(t *testing.T) {
	require.NoError(t, runCLI(t.Context(), func(context.Context) error { return nil }))

	errTest := errors.New("test")
	require.ErrorIs(t, runCLI(t.Context(), func(context.Context) error { return errTest }), errTest)

	err := runCLI(t.Context(), func(context.Context) error {
		cli.Fatalf("bad prefs: %v\n", 1)
		panic("Fatalf returned")
	})
	require.EqualError(t, err, "bad prefs: 1")

	// As tailscale up does for errors from the bus.
	err = runCLI(t.Context(), func(ctx context.Context) error {
		go cli.Fatalf("backend error: %v\n", 2)
		<-ctx.Done()
		return ctx.Err()
	})
	require.EqualError(t, err, "backend error: 2")
}
