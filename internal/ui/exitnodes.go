package ui

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"sync"

	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// lastExitNodes remembers the last concrete (non-automatic) exit node
// observed in use for each Tailscale profile, persisted under
// $XDG_STATE_HOME. It is safe for concurrent use by the GTK main thread
// and the tray's D-Bus goroutines.
type lastExitNodes struct {
	mu         sync.Mutex
	path       string
	active     ipn.ProfileID
	byProfile  map[ipn.ProfileID]tailcfg.StableNodeID
	saveFailed bool
}

func lastExitNodesPath() string {
	return stateFilePath("last-exit-nodes.json")
}

func loadLastExitNodes(path string) *lastExitNodes {
	l := &lastExitNodes{
		path:      path,
		byProfile: make(map[ipn.ProfileID]tailcfg.StableNodeID),
	}
	if path == "" {
		return l
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Error("read last exit nodes", "path", path, "err", err)
		}
		return l
	}
	if err := json.Unmarshal(data, &l.byProfile); err != nil {
		slog.Error("read last exit nodes", "path", path, "err", err)
		l.byProfile = make(map[ipn.ProfileID]tailcfg.StableNodeID)
	}
	if l.byProfile == nil {
		l.byProfile = make(map[ipn.ProfileID]tailcfg.StableNodeID)
	}
	return l
}

// setActive updates the currently active profile ID.
func (l *lastExitNodes) setActive(profile ipn.ProfileID) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = profile
}

// record remembers id as the last concrete exit node for profile. Empty
// IDs and automatic placeholders ("auto:*") are ignored.
func (l *lastExitNodes) record(profile ipn.ProfileID, id tailcfg.StableNodeID) {
	if l == nil || profile == "" || id == "" {
		return
	}
	if _, ok := ipn.ParseAutoExitNodeString(id); ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byProfile == nil {
		l.byProfile = make(map[ipn.ProfileID]tailcfg.StableNodeID)
	}
	if l.byProfile[profile] == id {
		return
	}
	l.byProfile[profile] = id
	l.saveLocked()
}

// current returns the remembered concrete exit node for the active
// profile. If s is non-nil, it only returns the ID when that peer is
// still present as an exit node option in s.
func (l *lastExitNodes) current(s *tsutil.IPNStatus) tailcfg.StableNodeID {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	id := l.byProfile[l.active]
	l.mu.Unlock()
	if id == "" {
		return ""
	}
	if s != nil {
		peer, ok := s.Peers[id]
		if !ok || !peerIsExitNodeOption(peer) {
			return ""
		}
	}
	return id
}

// prune forgets remembered exit nodes for profiles not in profiles.
func (l *lastExitNodes) prune(profiles []ipn.LoginProfile) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed := false
	for id := range l.byProfile {
		if !slices.ContainsFunc(profiles, func(p ipn.LoginProfile) bool { return p.ID == id }) {
			delete(l.byProfile, id)
			changed = true
		}
	}
	if changed {
		l.saveLocked()
	}
}

func (l *lastExitNodes) saveLocked() {
	if l.path == "" {
		return
	}
	data, err := json.Marshal(l.byProfile)
	if err == nil {
		err = writeFileAtomic(l.path, data)
	}
	if err != nil {
		if !l.saveFailed {
			slog.Error("save last exit nodes", "path", l.path, "err", err)
			l.saveFailed = true
		}
		return
	}
	l.saveFailed = false
}
