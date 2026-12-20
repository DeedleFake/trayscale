package tsutil

import (
	"testing"

	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
)

func TestProfileLabels(t *testing.T) {
	t.Run("unique names unchanged", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p1", Name: "alice@example.com"},
			{ID: "p2", Name: "bob@example.com"},
		}, false)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "alice@example.com",
			"p2": "bob@example.com",
		}, got)
	})

	t.Run("duplicate names disambiguated by tailnet", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p1", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DisplayName: "Personal"}},
			{ID: "p2", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DomainName: "corp.ts.net"}},
		}, false)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "alice@example.com (Personal)",
			"p2": "alice@example.com (corp.ts.net)",
		}, got)
	})

	t.Run("duplicate names and tailnets disambiguated by control host", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p1", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DomainName: "home.ts.net"}, ControlURL: "https://controlplane.tailscale.com"},
			{ID: "p2", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DomainName: "home.ts.net"}, ControlURL: "https://headscale.example.com"},
		}, false)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "alice@example.com (home.ts.net, controlplane.tailscale.com)",
			"p2": "alice@example.com (home.ts.net, headscale.example.com)",
		}, got)
	})

	t.Run("identical metadata falls back to profile ID", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p1", Name: "alice@example.com"},
			{ID: "p2", Name: "alice@example.com"},
		}, false)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "alice@example.com (p1)",
			"p2": "alice@example.com (p2)",
		}, got)
	})

	t.Run("private single profile", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p1", Name: "alice@example.com"},
		}, true)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "profile@example.com",
		}, got)
	})

	t.Run("private multiple profiles stay distinct and order-independent", func(t *testing.T) {
		got := ProfileLabels([]ipn.LoginProfile{
			{ID: "p2", Name: "bob@example.com"},
			{ID: "p1", Name: "alice@example.com"},
		}, true)
		require.Equal(t, map[ipn.ProfileID]string{
			"p1": "profile-1@example.com",
			"p2": "profile-2@example.com",
		}, got)
	})
}
