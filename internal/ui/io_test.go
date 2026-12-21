package ui

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"deedles.dev/trayscale/internal/tsutil"
	"github.com/stretchr/testify/require"
	"tailscale.com/client/tailscale/apitype"
)

func TestAutoSaveState(t *testing.T) {
	var s autoSaveState
	keyA := profileFile{profile: "pA", name: "a.txt"}
	keyB := profileFile{profile: "pB", name: "a.txt"}

	attemptA, ok := s.start(keyA)
	require.True(t, ok)
	_, ok = s.start(keyA)
	require.False(t, ok, "duplicate in-flight start for same profile and file")

	releaseB, ok := s.acquire(keyB)
	require.True(t, ok, "in-flight lock must be scoped per profile")
	require.Equal(t, map[string]bool{"a.txt": true}, s.pruneAndSkip("pA", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))
	require.Equal(t, map[string]bool{"a.txt": true}, s.pruneAndSkip("pB", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))
	releaseB()

	// ErrProfileChanged never poisons failed.
	require.False(t, s.finish(attemptA, tsutil.ErrProfileChanged))
	require.Empty(t, s.pruneAndSkip("pA", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))

	// Real error records failure scoped to pA only.
	attemptA, ok = s.start(keyA)
	require.True(t, ok)
	require.False(t, s.finish(attemptA, errors.New("disk full")))
	require.Equal(t, map[string]bool{"a.txt": true}, s.pruneAndSkip("pA", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))
	require.Empty(t, s.pruneAndSkip("pB", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))

	// Pruning vanished files only drops them for that profile.
	require.Empty(t, s.pruneAndSkip("pA", nil))
	require.Empty(t, s.pruneAndSkip("pA", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))

	// Clearing failures while a save is in flight makes finish ask for a retry instead of recording a failure.
	attemptA, ok = s.start(keyA)
	require.True(t, ok)
	s.clearFailures()
	require.True(t, s.finish(attemptA, errors.New("stale dir")))
	require.Empty(t, s.pruneAndSkip("pA", map[string]apitype.WaitingFile{"a.txt": {Name: "a.txt"}}))

	// Unusable directory logging is deduplicated per dir and reset on clearFailures/clearDirBad.
	require.True(t, s.markDirBad("/missing"))
	require.False(t, s.markDirBad("/missing"))
	require.True(t, s.markDirBad("/other"))
	s.clearDirBad()
	require.True(t, s.markDirBad("/other"))
	s.clearFailures()
	require.True(t, s.markDirBad("/other"))
}

func TestCopyWithDigest(t *testing.T) {
	var buf bytes.Buffer
	d1, err := copyWithDigest(&buf, strings.NewReader("hello"), 5)
	require.NoError(t, err)
	require.True(t, d1.valid())
	require.Equal(t, "hello", buf.String())

	d2, err := copyWithDigest(&bytes.Buffer{}, strings.NewReader("world"), 5)
	require.NoError(t, err)
	require.NotEqual(t, d1, d2)
}
