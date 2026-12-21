package tsutil

import (
	"encoding/json/v2"
	"net/http"
	"net/netip"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

func TestSetUseExitNodeFallback(t *testing.T) {
	tests := []struct {
		name         string
		use          bool
		wantError    bool
		wantRequests []string
	}{
		{
			name:      "failed disable preserves the error",
			wantError: true,
			wantRequests: []string{
				"PATCH /localapi/v0/prefs",
				"POST /localapi/v0/set-use-exit-node-enabled?enabled=false",
			},
		},
		{
			name: "failed enable still selects a suggested exit node",
			use:  true,
			wantRequests: []string{
				"POST /localapi/v0/set-use-exit-node-enabled?enabled=true",
				"GET /localapi/v0/suggest-exit-node",
				"PATCH /localapi/v0/prefs",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/localapi/v0/set-use-exit-node-enabled", "/localapi/v0/suggest-exit-node", "/localapi/v0/prefs":
					mu.Lock()
					requests = append(requests, r.Method+" "+r.URL.RequestURI())
					mu.Unlock()
				default:
					http.NotFound(w, r)
					return
				}
				switch r.URL.Path {
				case "/localapi/v0/set-use-exit-node-enabled":
					http.Error(w, "disable denied", http.StatusInternalServerError)
				case "/localapi/v0/suggest-exit-node":
					json.MarshalWrite(w, apitype.ExitNodeSuggestionResponse{ID: "suggested"})
				case "/localapi/v0/prefs":
					json.MarshalWrite(w, ipn.Prefs{})
				}
			})}
			l := listenLocalAPI(t)
			go srv.Serve(l)
			defer srv.Close()

			_, err := SetUseExitNode(t.Context(), test.use, SelectPreviousExitNode, ConcreteExitNode{})
			if test.wantError {
				require.ErrorContains(t, err, "disable denied")
			} else {
				require.NoError(t, err)
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, test.wantRequests, requests)
		})
	}
}

func TestExitNodeClearsStaleIP(t *testing.T) {
	const selected = tailcfg.StableNodeID("selected")
	updatedPrefs := make(chan ipn.Prefs, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/localapi/v0/prefs" {
			http.NotFound(w, r)
			return
		}
		var edit ipn.MaskedPrefs
		if err := json.UnmarshalRead(r.Body, &edit); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		prefs := ipn.Prefs{ExitNodeIP: netip.MustParseAddr("100.64.0.1")}
		prefs.ApplyEdits(&edit)
		updatedPrefs <- prefs
		json.MarshalWrite(w, prefs)
	})}
	l := listenLocalAPI(t)
	go srv.Serve(l)
	defer srv.Close()

	require.NoError(t, ExitNode(t.Context(), selected))
	select {
	case prefs := <-updatedPrefs:
		require.Equal(t, selected, prefs.ExitNodeID)
		require.False(t, prefs.ExitNodeIP.IsValid())
	default:
		t.Fatal("no exit-node preference update received")
	}
}

// fakeExitNodeDaemon serves the parts of the LocalAPI that exit node
// selection uses, keeping prefs between requests and mirroring
// tailscaled's adjustEditPrefsLocked.
type fakeExitNodeDaemon struct {
	mu    sync.Mutex
	prefs ipn.Prefs
	// restore is applied when exit node use is turned on. If it is
	// zero, prior is restored the way the daemon does it.
	restore ipn.Prefs
	prior   tailcfg.StableNodeID
}

func (d *fakeExitNodeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()

	switch r.URL.Path {
	case "/localapi/v0/set-use-exit-node-enabled":
		if r.URL.Query().Get("enabled") != "true" {
			if d.prefs.ExitNodeID == "" {
				return
			}
			d.prior = d.prefs.ExitNodeID
			if d.prefs.AutoExitNode.IsSet() {
				d.prior = tailcfg.StableNodeID(ipn.AutoExitNodePrefix + d.prefs.AutoExitNode)
			}
			d.prefs.ExitNodeID = ""
			d.prefs.AutoExitNode = ""
			return
		}
		if d.restore.ExitNodeID != "" {
			d.prefs.ExitNodeID = d.restore.ExitNodeID
			d.prefs.AutoExitNode = d.restore.AutoExitNode
			return
		}
		if d.prior == "" {
			http.Error(w, "no prior exit node to enable", http.StatusInternalServerError)
			return
		}
		d.prefs.ExitNodeID = d.prior
		if expr, ok := ipn.ParseAutoExitNodeString(d.prior); ok {
			d.prefs.AutoExitNode = expr
			d.prefs.ExitNodeID = "auto:any"
		}
	case "/localapi/v0/suggest-exit-node":
		json.MarshalWrite(w, apitype.ExitNodeSuggestionResponse{ID: "suggested"})
	case "/localapi/v0/prefs":
		if r.Method == http.MethodPatch {
			var edit ipn.MaskedPrefs
			if err := json.UnmarshalRead(r.Body, &edit); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			// Mirror tailscaled's adjustEditPrefsLocked (ipn/ipnlocal/local.go).
			if edit.ExitNodeIDSet && edit.ExitNodeID == "" && !edit.InternalExitNodePriorSet {
				d.prior = ""
			}
			if edit.AutoExitNodeSet && edit.AutoExitNode == "" && d.prefs.ExitNodeID == ipn.UnresolvedExitNodeID {
				edit.ExitNodeIDSet = true
				edit.ExitNodeID = ""
			}
			if (edit.ExitNodeIDSet || edit.ExitNodeIPSet) && !edit.AutoExitNodeSet {
				edit.AutoExitNodeSet = true
				edit.AutoExitNode = ""
			}
			d.prefs.ApplyEdits(&edit)
			if edit.AutoExitNodeSet && edit.AutoExitNode.IsSet() && d.prefs.ExitNodeID == "" {
				d.prefs.ExitNodeID = "auto:any"
			}
		}
		json.MarshalWrite(w, d.prefs)
	default:
		http.NotFound(w, r)
	}
}

func mustConcreteExitNode(t *testing.T, id tailcfg.StableNodeID) ConcreteExitNode {
	t.Helper()
	n, ok := ParseConcreteExitNode(id)
	require.True(t, ok)
	return n
}

func TestSetUseExitNodeSelection(t *testing.T) {
	remembered := mustConcreteExitNode(t, "remembered")
	tests := []struct {
		name                       string
		sel                        ExitNodeSelection
		prev                       ConcreteExitNode
		restore                    ipn.Prefs
		wantID                     tailcfg.StableNodeID
		wantAuto                   ipn.ExitNodeExpression
		wantRecommendedForPrevious bool
	}{
		{
			name:     "recommended turns on automatic selection",
			sel:      SelectRecommendedExitNode,
			restore:  ipn.Prefs{ExitNodeID: "previous"},
			wantID:   "auto:any",
			wantAuto: ipn.AnyExitNode,
		},
		{
			name:    "previous keeps the restored node",
			sel:     SelectPreviousExitNode,
			restore: ipn.Prefs{ExitNodeID: "previous"},
			wantID:  "previous",
		},
		{
			name:    "previous leaves restored automatic selection",
			sel:     SelectPreviousExitNode,
			restore: ipn.Prefs{ExitNodeID: "resolved", AutoExitNode: ipn.AnyExitNode},
			wantID:  "resolved",
		},
		{
			name:                       "previous pins a node when automatic selection is unresolved",
			sel:                        SelectPreviousExitNode,
			restore:                    ipn.Prefs{ExitNodeID: "auto:any", AutoExitNode: ipn.AnyExitNode},
			wantID:                     "suggested",
			wantRecommendedForPrevious: true,
		},
		{
			name:    "previous uses remembered node when automatic selection is unresolved",
			sel:     SelectPreviousExitNode,
			prev:    remembered,
			restore: ipn.Prefs{ExitNodeID: "auto:any", AutoExitNode: ipn.AnyExitNode},
			wantID:  "remembered",
		},
		{
			name:   "previous uses remembered node when daemon has no prior",
			sel:    SelectPreviousExitNode,
			prev:   remembered,
			wantID: "remembered",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := &fakeExitNodeDaemon{restore: test.restore}
			srv := &http.Server{Handler: d}
			l := listenLocalAPI(t)
			go srv.Serve(l)
			defer srv.Close()

			recommendedForPrevious, err := SetUseExitNode(t.Context(), true, test.sel, test.prev)
			require.NoError(t, err)
			require.Equal(t, test.wantRecommendedForPrevious, recommendedForPrevious)
			d.mu.Lock()
			defer d.mu.Unlock()
			require.Equal(t, test.wantID, d.prefs.ExitNodeID)
			require.Equal(t, test.wantAuto, d.prefs.AutoExitNode)
		})
	}
}

func TestExitNodeReplacesUnresolvedAuto(t *testing.T) {
	d := &fakeExitNodeDaemon{
		prefs: ipn.Prefs{ExitNodeID: ipn.UnresolvedExitNodeID, AutoExitNode: ipn.AnyExitNode},
	}
	srv := &http.Server{Handler: d}
	l := listenLocalAPI(t)
	go srv.Serve(l)
	defer srv.Close()

	require.NoError(t, ExitNode(t.Context(), "selected"))
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, tailcfg.StableNodeID("selected"), d.prefs.ExitNodeID)
	require.False(t, d.prefs.AutoExitNode.IsSet())
}

func TestDisableExitNodeIsAtomic(t *testing.T) {
	var edits []ipn.MaskedPrefs
	var getPrefsCalls int
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/localapi/v0/prefs":
			if r.Method == http.MethodGet {
				getPrefsCalls++
				json.MarshalWrite(w, ipn.Prefs{})
				return
			}
			var edit ipn.MaskedPrefs
			require.NoError(t, json.UnmarshalRead(r.Body, &edit))
			edits = append(edits, edit)
			json.MarshalWrite(w, ipn.Prefs{})
		case "/localapi/v0/set-use-exit-node-enabled":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})}
	l := listenLocalAPI(t)
	go srv.Serve(l)
	defer srv.Close()

	require.NoError(t, DisableExitNode(t.Context()))
	require.Zero(t, getPrefsCalls, "DisableExitNode must not read prefs before clearing AutoExitNode")
	require.Len(t, edits, 1)
	require.True(t, edits[0].AutoExitNodeSet)
	require.False(t, edits[0].AutoExitNode.IsSet())
	require.False(t, edits[0].ExitNodeIDSet)
	require.False(t, edits[0].ExitNodeIPSet)
}

func TestSetUseExitNodePreviousAfterAutomatic(t *testing.T) {
	d := &fakeExitNodeDaemon{prefs: ipn.Prefs{ExitNodeID: "resolved", AutoExitNode: ipn.AnyExitNode}}
	srv := &http.Server{Handler: d}
	l := listenLocalAPI(t)
	go srv.Serve(l)
	defer srv.Close()

	_, err := SetUseExitNode(t.Context(), false, SelectPreviousExitNode, ConcreteExitNode{})
	require.NoError(t, err)
	_, err = SetUseExitNode(t.Context(), true, SelectPreviousExitNode, ConcreteExitNode{})
	require.NoError(t, err)
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, tailcfg.StableNodeID("resolved"), d.prefs.ExitNodeID)
	require.False(t, d.prefs.AutoExitNode.IsSet())
}

func TestDisableExitNodePreservesPriorWhileWaiting(t *testing.T) {
	d := &fakeExitNodeDaemon{
		prefs: ipn.Prefs{ExitNodeID: "auto:any", AutoExitNode: ipn.AnyExitNode},
		prior: "previous",
	}
	srv := &http.Server{Handler: d}
	l := listenLocalAPI(t)
	go srv.Serve(l)
	defer srv.Close()

	require.NoError(t, DisableExitNode(t.Context()))
	d.mu.Lock()
	require.Equal(t, tailcfg.StableNodeID(""), d.prefs.ExitNodeID)
	require.False(t, d.prefs.AutoExitNode.IsSet())
	require.Equal(t, tailcfg.StableNodeID("previous"), d.prior)
	d.mu.Unlock()

	recommendedForPrevious, err := SetUseExitNode(t.Context(), true, SelectPreviousExitNode, ConcreteExitNode{})
	require.NoError(t, err)
	require.False(t, recommendedForPrevious)
	d.mu.Lock()
	defer d.mu.Unlock()
	require.Equal(t, tailcfg.StableNodeID("previous"), d.prefs.ExitNodeID)
	require.False(t, d.prefs.AutoExitNode.IsSet())
}

func TestParseExitNodeSelection(t *testing.T) {
	for _, sel := range []ExitNodeSelection{SelectPreviousExitNode, SelectRecommendedExitNode} {
		require.Equal(t, sel, ParseExitNodeSelection(sel.String()))
	}
	require.Equal(t, SelectPreviousExitNode, ParseExitNodeSelection("bogus"))
}
