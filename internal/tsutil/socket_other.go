//go:build !linux

package tsutil

// SocketOrphaned reports whether tailscaled can't be reached until
// Trayscale restarts. That only happens in a Flatpak sandbox, so only
// on Linux.
func SocketOrphaned() bool { return false }
