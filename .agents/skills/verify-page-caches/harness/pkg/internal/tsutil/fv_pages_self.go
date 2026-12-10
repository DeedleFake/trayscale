package tsutil

// Added to package tsutil only by .agents/fv/fv-harness for
// verify-page-caches, so that a harness in another package can give an
// IPNStatus a self node, which is unexported.

import "tailscale.com/tailcfg"

// FVPagesSetSelf sets s's self node.
func FVPagesSetSelf(s *IPNStatus, self tailcfg.NodeView) {
	s.self = self
}
