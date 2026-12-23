//go:build !linux

package tsutil

// MaybeRunSocketHelper is a no-op outside Linux, where Flatpak
// sandboxes do not run.
func MaybeRunSocketHelper([]string) (int, bool) { return 0, false }
