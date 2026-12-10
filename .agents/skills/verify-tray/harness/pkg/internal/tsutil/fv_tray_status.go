package tsutil

// Added to package tsutil only by .agents/fv/fv-harness for verify-tray,
// so that a harness in another package can build an IPNStatus with a
// self node, which is unexported.

import (
	"net/netip"

	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// FVTrayStatus returns a status in state, with a self node named name
// at addr if name isn't empty, and an exit node set if exit is true.
func FVTrayStatus(state ipn.State, name string, addr netip.Prefix, exit bool) *IPNStatus {
	prefs := new(ipn.Prefs)
	if exit {
		prefs.ExitNodeID = "exit"
	}
	s := IPNStatus{State: state, Prefs: prefs.View()}
	if name != "" {
		n := &tailcfg.Node{ID: 1, StableID: "self", Name: name + ".example.ts.net.", ComputedName: name, ComputedNameWithHost: name}
		if addr.IsValid() {
			n.Addresses = []netip.Prefix{addr}
		}
		s.self = n.View()
	}
	return s.copy()
}
