package tsutil

// Added to package tsutil only by .agents/fv/fv-harness for
// verify-mullvad-page, so that a harness in another package can give an
// IPNStatus a self node, which is unexported.

import "tailscale.com/tailcfg"

// FVSetSelf sets s's self node.
func FVSetSelf(s *IPNStatus, self tailcfg.NodeView) {
	s.self = self
}
