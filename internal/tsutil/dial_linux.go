package tsutil

import (
	"context"
	"fmt"
	"net"

	"deedles.dev/trayscale/internal/socket"
	"tailscale.com/paths"
	"tailscale.com/safesocket"
)

func init() {
	d := &socket.Dialer{Dial: safesocket.ConnectContext}
	localClient.Dial = func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != "local-tailscaled.sock:80" {
			return nil, fmt.Errorf("unexpected URL address %q", addr)
		}
		sock := localClient.Socket
		if sock == "" {
			sock = paths.DefaultTailscaledSocket()
		}
		return d.DialContext(ctx, sock)
	}
}
