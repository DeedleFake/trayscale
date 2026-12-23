//go:build !linux

package socket

import (
	"context"
	"net"
)

// Dialer dials Unix domain sockets. Stale Flatpak bind-mount recovery
// is only implemented on Linux.
type Dialer struct {
	// Dial connects to a Unix socket at path. If nil, net.Dialer is used.
	Dial func(ctx context.Context, path string) (net.Conn, error)
}

// DialContext connects to the Unix domain socket at path.
func (d *Dialer) DialContext(ctx context.Context, path string) (net.Conn, error) {
	if d.Dial != nil {
		return d.Dial(ctx, path)
	}
	var std net.Dialer
	return std.DialContext(ctx, "unix", path)
}

// Close is a no-op outside Linux.
func (d *Dialer) Close() {}

// MaybeRunHelper is a no-op outside Linux, where Flatpak sandboxes do
// not run.
func MaybeRunHelper([]string) (int, bool) { return 0, false }
