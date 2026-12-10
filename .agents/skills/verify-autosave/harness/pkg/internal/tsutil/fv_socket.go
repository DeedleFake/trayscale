package tsutil

// Added to package tsutil only by .agents/fv/fv-harness for
// verify-autosave, verify-profile-dropdown, and verify-open-files, so
// that a harness in another package can point LocalAPI calls at its
// own fake socket instead of tailscaled's.

import (
	"context"
	"net"
	"net/http"
)

// FVUseSocket sends every LocalAPI call to the unix socket at path.
func FVUseSocket(path string) {
	localClient.Socket, localClient.UseSocketOnly = path, true
	localClient.Transport = &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		},
	}
}
