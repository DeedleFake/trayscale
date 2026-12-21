package ui

import (
	"testing"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"deedles.dev/trayscale/internal/tsutil"
	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

func testMullvadSelf() tailcfg.NodeView {
	return (&tailcfg.Node{
		ID:       1,
		StableID: "self",
		CapMap:   tailcfg.NodeCapMap{"mullvad": nil},
	}).View()
}

func testMullvadPeer(id, hostname, name, country, cc, city, cityCode string) tailcfg.NodeView {
	hi := &tailcfg.Hostinfo{
		Hostname: hostname,
		Location: &tailcfg.Location{
			Country:     country,
			CountryCode: cc,
			City:        city,
			CityCode:    cityCode,
		},
	}
	return (&tailcfg.Node{
		StableID: tailcfg.StableNodeID(id),
		Name:     name,
		Hostinfo: hi.View(),
		Tags:     []string{"tag:mullvad-exit-node"},
	}).View()
}

func TestSameMullvadPeerMeta(t *testing.T) {
	base := testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "sto")
	require.True(t, sameMullvadPeerMeta(base, base))

	// A refreshed NodeView with identical Mullvad metadata but a different
	// non-Mullvad field (e.g. Online) must still compare equal.
	online := true
	refreshed := base.AsStruct()
	refreshed.Online = &online
	require.True(t, sameMullvadPeerMeta(base, refreshed.View()))

	// Any change to fields used for display, grouping, sorting, or search
	// must compare unequal.
	cases := []struct {
		name string
		peer tailcfg.NodeView
	}{
		{"name", testMullvadPeer("m1", "se-sto-wg-001", "other.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "sto")},
		{"hostname", testMullvadPeer("m1", "se-sto-wg-002", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "sto")},
		{"country", testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sverige", "SE", "Stockholm", "sto")},
		{"countryCode", testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "NO", "Stockholm", "sto")},
		{"city", testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Gothenburg", "sto")},
		{"cityCode", testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "got")},
		{"noHostinfo", (&tailcfg.Node{StableID: "m1", Name: "se-sto-wg-001.mullvad.ts.net."}).View()},
		{"noLocation", (&tailcfg.Node{StableID: "m1", Name: "se-sto-wg-001.mullvad.ts.net.", Hostinfo: (&tailcfg.Hostinfo{Hostname: "se-sto-wg-001"}).View()}).View()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, sameMullvadPeerMeta(base, tc.peer))
			require.False(t, sameMullvadPeerMeta(tc.peer, base))
		})
	}
}

func TestMullvadPageInPlaceEditsAndRefresh(t *testing.T) {
	requireGTK(t)

	self := testMullvadSelf()
	makeStatus := func(exitID tailcfg.StableNodeID, peers ...tailcfg.NodeView) *tsutil.IPNStatus {
		s := &tsutil.IPNStatus{
			State: ipn.Running,
			Prefs: (&ipn.Prefs{ExitNodeID: exitID}).View(),
			Peers: make(map[tailcfg.StableNodeID]tailcfg.NodeView, len(peers)),
		}
		s.SetSelf(self)
		for _, p := range peers {
			s.Peers[p.StableID()] = p
		}
		return s
	}

	p1 := testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "sto")
	p2 := testMullvadPeer("m2", "us-nyc-wg-001", "us-nyc-wg-001.mullvad.ts.net.", "USA", "US", "New York, NY", "nyc")

	stack := adw.NewViewStack()
	defer stack.Unref()
	s0 := makeStatus("", p1, p2)
	page := NewMullvadPage(&App{}, s0)
	vp := stack.AddNamed(page.Widget(), "mullvad")
	page.Bind(vp)
	vp.Unref()
	defer func() {
		stack.Remove(page.Widget())
		page.Widget().Unref()
	}()

	require.True(t, page.Update(s0))
	require.Contains(t, page.locations, "SE")
	require.Contains(t, page.locations, "US")

	// Unchanged metadata refresh updates the stored peer pointer cleanly.
	p1Copy := testMullvadPeer("m1", "se-sto-wg-001", "se-sto-wg-001.mullvad.ts.net.", "Sweden", "SE", "Stockholm", "sto")
	require.True(t, page.Update(makeStatus("", p1Copy, p2)))
	require.Equal(t, p1Copy, page.exitNodes["m1"].peer)
	require.Equal(t, "Stockholm", page.exitNodes["m1"].title)
	require.Equal(t, "se-sto-wg-001", page.exitNodes["m1"].hostname)

	// In-place country move in grouped mode moves row and drops empty country.
	p1Moved := testMullvadPeer("m1", "de-fra-wg-001", "de-fra-wg-001.mullvad.ts.net.", "Germany", "DE", "Frankfurt", "fra")
	require.True(t, page.Update(makeStatus("", p1Moved, p2)))
	require.NotContains(t, page.locations, "SE")
	require.Contains(t, page.locations, "DE")
	require.Equal(t, "DE", page.exitNodes["m1"].country)
	require.Equal(t, "Frankfurt", page.exitNodes["m1"].title)
	require.Equal(t, "de-fra-wg-001", page.exitNodes["m1"].hostname)

	// While searching, an in-place edit that flips match status updates
	// match and empty state.
	page.setQuery("berlin")
	require.True(t, page.empty)
	require.False(t, page.exitNodes["m1"].match)

	p1Berlin := testMullvadPeer("m1", "de-ber-wg-001", "de-ber-wg-001.mullvad.ts.net.", "Germany", "DE", "Berlin", "ber")
	require.True(t, page.Update(makeStatus("", p1Berlin, p2)))
	require.False(t, page.empty)
	require.True(t, page.exitNodes["m1"].match)
	require.Contains(t, page.exitNodes["m1"].title, "Berlin")

	// A cityCode/FQDN-only edit while searching still re-evaluates match.
	page.setQuery("specialalias")
	require.True(t, page.empty)
	p1Alias := testMullvadPeer("m1", "de-ber-wg-001", "specialalias.mullvad.ts.net.", "Germany", "DE", "Berlin", "ber")
	require.True(t, page.Update(makeStatus("", p1Alias, p2)))
	require.False(t, page.empty)
	require.True(t, page.exitNodes["m1"].match)
}
