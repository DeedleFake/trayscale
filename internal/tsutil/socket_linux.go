package tsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"tailscale.com/paths"
)

// SocketOrphaned reports whether tailscaled can't be reached until
// Trayscale restarts, even if tailscaled is running, because the
// Flatpak sandbox doesn't have the current directory of its socket.
//
// Flatpak bind mounts /run/tailscale into the sandbox when the app
// starts. systemd deletes that directory when tailscaled stops and
// makes a new one when it starts, such as when Tailscale is upgraded.
// The sandbox keeps the deleted one, which stays empty. If there's no
// directory when the app starts, as tailscaled isn't running, the
// sandbox never gets one.
func SocketOrphaned() bool {
	socket := localClient.Socket
	if socket == "" {
		socket = paths.DefaultTailscaledSocket()
	}
	_, err := os.Stat("/.flatpak-info")
	return dirOrphaned(filepath.Dir(socket), err == nil)
}

// dirOrphaned reports whether path leads to a deleted directory, or to
// nothing in a sandbox, where a directory made later doesn't show up.
func dirOrphaned(path string, sandboxed bool) bool {
	if dirDeleted(path) {
		return true
	}
	_, err := os.Stat(path)
	return sandboxed && errors.Is(err, fs.ErrNotExist)
}

// dirDeleted reports whether path still leads to a directory that has
// been deleted. A directory that just doesn't exist doesn't count.
func dirDeleted(path string) bool {
	var st syscall.Stat_t
	err := syscall.Stat(path, &st)
	return err == nil && st.Mode&syscall.S_IFMT == syscall.S_IFDIR && st.Nlink == 0
}
