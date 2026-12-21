package ui

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"deedles.dev/trayscale/internal/tsutil"
	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

func TestLastExitNodesRecordAndCurrent(t *testing.T) {
	l := loadLastExitNodes("")
	l.setActive("pA")

	l.record("pA", "")
	l.record("pA", "auto:any")
	require.False(t, l.current(nil).Valid())

	l.record("pA", "node-a")
	l.record("pB", "node-b")
	require.Equal(t, tailcfg.StableNodeID("node-a"), l.current(nil).ID())

	statusWithOption := &tsutil.IPNStatus{
		Peers: map[tailcfg.StableNodeID]tailcfg.NodeView{
			"node-a": (&tailcfg.Node{
				StableID:   "node-a",
				AllowedIPs: []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6()},
			}).View(),
		},
	}
	require.Equal(t, tailcfg.StableNodeID("node-a"), l.current(statusWithOption).ID())

	statusWithoutOption := &tsutil.IPNStatus{
		Peers: map[tailcfg.StableNodeID]tailcfg.NodeView{
			"node-a": (&tailcfg.Node{StableID: "node-a"}).View(),
		},
	}
	require.False(t, l.current(statusWithoutOption).Valid())

	l.setActive("pB")
	require.Equal(t, tailcfg.StableNodeID("node-b"), l.current(nil).ID())
}

func TestLastExitNodesPersistAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "trayscale", "last-exit-nodes.json")

	l := loadLastExitNodes(path)
	l.record("pA", "node-a")
	l.record("pB", "node-b")

	l = loadLastExitNodes(path)
	l.setActive("pA")
	require.Equal(t, tailcfg.StableNodeID("node-a"), l.current(nil).ID())

	l.prune([]ipn.LoginProfile{{ID: "pB"}})
	l = loadLastExitNodes(path)
	l.setActive("pA")
	require.False(t, l.current(nil).Valid())
	l.setActive("pB")
	require.Equal(t, tailcfg.StableNodeID("node-b"), l.current(nil).ID())

	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1, "a temporary file was left behind")
}

func TestLastExitNodesFallback(t *testing.T) {
	dir := t.TempDir()

	corrupt := filepath.Join(dir, "corrupt.json")
	require.NoError(t, os.WriteFile(corrupt, []byte("{"), 0o600))
	l := loadLastExitNodes(corrupt)
	l.setActive("pA")
	require.False(t, l.current(nil).Valid())
	l.record("pA", "node-a")
	l = loadLastExitNodes(corrupt)
	l.setActive("pA")
	require.Equal(t, tailcfg.StableNodeID("node-a"), l.current(nil).ID())

	withAuto := filepath.Join(dir, "auto.json")
	require.NoError(t, os.WriteFile(withAuto, []byte(`{"pA":"auto:any","pB":"node-b"}`), 0o600))
	l = loadLastExitNodes(withAuto)
	l.setActive("pA")
	require.False(t, l.current(nil).Valid())
	l.setActive("pB")
	require.Equal(t, tailcfg.StableNodeID("node-b"), l.current(nil).ID())
}
