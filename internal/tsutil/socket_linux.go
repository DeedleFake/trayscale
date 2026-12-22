package tsutil

import (
	"path/filepath"
	"syscall"

	"tailscale.com/paths"
)

// SocketOrphaned reports whether the directory that holds tailscaled's
// socket has been deleted but is still mounted here, which means that
// tailscaled can't be reached again until Trayscale restarts.
//
// Flatpak bind mounts /run/tailscale into the sandbox when the app
// starts. systemd deletes that directory when tailscaled stops and
// makes a new one when it starts, such as when Tailscale is upgraded.
// The sandbox keeps the deleted one, which stays empty.
func SocketOrphaned() bool {
	socket := localClient.Socket
	if socket == "" {
		socket = paths.DefaultTailscaledSocket()
	}
	return dirDeleted(filepath.Dir(socket))
}

// dirDeleted reports whether path still leads to a directory that has
// been deleted. A directory that just doesn't exist doesn't count.
func dirDeleted(path string) bool {
	var st syscall.Stat_t
	err := syscall.Stat(path, &st)
	return err == nil && st.Mode&syscall.S_IFMT == syscall.S_IFDIR && st.Nlink == 0
}
