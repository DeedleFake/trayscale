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

// lastExitNodes persists the last concrete exit node observed in use
// for each Tailscale profile under $XDG_STATE_HOME.
type lastExitNodes struct {
	mu         sync.Mutex
	path       string
	active     ipn.ProfileID
	byProfile  map[ipn.ProfileID]tsutil.ConcreteExitNode
	saveFailed bool
}

func lastExitNodesPath() string {
	return stateFilePath("last-exit-nodes.json")
}

func loadLastExitNodes(path string) *lastExitNodes {
	l := &lastExitNodes{
		path:      path,
		byProfile: make(map[ipn.ProfileID]tsutil.ConcreteExitNode),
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
		l.byProfile = make(map[ipn.ProfileID]tsutil.ConcreteExitNode)
	}
	if l.byProfile == nil {
		l.byProfile = make(map[ipn.ProfileID]tsutil.ConcreteExitNode)
	}
	for profile, node := range l.byProfile {
		if profile == "" || !node.Valid() {
			delete(l.byProfile, profile)
		}
	}
	return l
}

func (l *lastExitNodes) setActive(profile ipn.ProfileID) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = profile
}

func (l *lastExitNodes) record(profile ipn.ProfileID, id tailcfg.StableNodeID) {
	node, ok := tsutil.ParseConcreteExitNode(id)
	if l == nil || profile == "" || !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byProfile == nil {
		l.byProfile = make(map[ipn.ProfileID]tsutil.ConcreteExitNode)
	}
	if l.byProfile[profile] == node {
		return
	}
	l.byProfile[profile] = node
	l.saveLocked()
}

func (l *lastExitNodes) current(s *tsutil.IPNStatus) tsutil.ConcreteExitNode {
	if l == nil {
		return tsutil.ConcreteExitNode{}
	}
	l.mu.Lock()
	node := l.byProfile[l.active]
	l.mu.Unlock()
	if !node.Valid() {
		return tsutil.ConcreteExitNode{}
	}
	if s != nil {
		peer, ok := s.Peers[node.ID()]
		if !ok || !peerIsExitNodeOption(peer) {
			return tsutil.ConcreteExitNode{}
		}
	}
	return node
}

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
