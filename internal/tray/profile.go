package tray

import (
	"strings"

	"deedles.dev/trayscale/internal/metadata"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
)

func profileLabels(profiles []ipn.LoginProfile) map[ipn.ProfileID]string {
	return tsutil.ProfileLabels(profiles, metadata.Private)
}

// escapeMnemonics escapes underscores in s so that dbusmenu doesn't treat them as mnemonic markers.
func escapeMnemonics(s string) string {
	return strings.ReplaceAll(s, "_", "__")
}
