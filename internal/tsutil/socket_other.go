//go:build !linux

package tsutil

// SocketOrphaned reports whether the directory that holds tailscaled's
// socket has been deleted but is still mounted here. That only happens
// in a Flatpak sandbox, so only on Linux.
func SocketOrphaned() bool { return false }
