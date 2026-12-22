package tsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDirDeleted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tailscale")
	require.False(t, dirDeleted(dir), "missing directory")

	require.NoError(t, os.Mkdir(dir, 0o755))
	require.False(t, dirDeleted(dir), "existing directory")

	// The open file keeps the deleted directory reachable, as a bind
	// mount does.
	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	held := fmt.Sprintf("/proc/self/fd/%d", f.Fd())
	require.False(t, dirDeleted(held), "held directory before it's deleted")

	require.NoError(t, os.Remove(dir))
	require.True(t, dirDeleted(held), "held directory after it's deleted")

	// tailscaled restarting makes a new directory at the same path,
	// which doesn't bring the old one back.
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.False(t, dirDeleted(dir), "new directory")
	require.True(t, dirDeleted(held), "held directory after a new one is made")
}

func TestDirOrphaned(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	require.False(t, dirOrphaned(dir, true), "existing directory in a sandbox")
	require.True(t, dirOrphaned(missing, true), "missing directory in a sandbox")
	require.False(t, dirOrphaned(missing, false), "missing directory outside of a sandbox")
}
