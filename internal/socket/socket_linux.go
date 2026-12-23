package socket

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const defaultMinRefreshInterval = 2 * time.Second

var defaultIsSandboxed = sync.OnceValue(func() bool {
	_, err := os.Stat("/.flatpak-info")
	return err == nil
})

// dirHandle holds a reference-counted directory FD opened in a fresh
// Flatpak sandbox so dials can reach the current socket via
// /proc/self/fd/<fd>/<base> even when this sandbox's bind mount is
// stale or missing.
type dirHandle struct {
	path string
	fd   int
	refs atomic.Int32
}

func newDirHandle(path string, fd int, initialRefs int32) *dirHandle {
	h := &dirHandle{path: path, fd: fd}
	h.refs.Store(initialRefs)
	return h
}

// acquire increments the handle's reference count. Callers must hold
// Dialer.mu so the cached handle has at least one live ref.
func (h *dirHandle) acquire() *dirHandle {
	h.refs.Add(1)
	return h
}

func (h *dirHandle) release() {
	if h.refs.Add(-1) == 0 {
		_ = unix.Close(h.fd)
	}
}

func (h *dirHandle) socketPath(base string) string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", h.fd, base)
}

// Dialer dials Unix domain sockets and, inside a Flatpak sandbox on
// Linux, transparently recovers when a bind-mounted socket directory
// has been deleted or was absent at launch by obtaining a fresh
// directory FD via org.freedesktop.portal.Flatpak.Spawn.
type Dialer struct {
	// Dial connects to a Unix socket at path. If nil, net.Dialer is used.
	Dial func(ctx context.Context, path string) (net.Conn, error)

	mu  sync.Mutex
	dir *dirHandle
	gen uint64

	refreshMu   sync.Mutex
	lastFail    time.Time
	lastFailErr error

	// Test seams (defaulted lazily when nil/zero).
	isSandboxed        func() bool
	fetchDirFD         func(ctx context.Context, dir string) (int, error)
	now                func() time.Time
	minRefreshInterval time.Duration
}

func (d *Dialer) sandboxed() bool {
	if d.isSandboxed != nil {
		return d.isSandboxed()
	}
	return defaultIsSandboxed()
}

func (d *Dialer) dialUnix(ctx context.Context, path string) (net.Conn, error) {
	if d.Dial != nil {
		return d.Dial(ctx, path)
	}
	var std net.Dialer
	return std.DialContext(ctx, "unix", path)
}

func (d *Dialer) fetchDir(ctx context.Context, dir string) (int, error) {
	if d.fetchDirFD != nil {
		return d.fetchDirFD(ctx, dir)
	}
	return spawnFlatpakSocketDirFD(ctx, dir)
}

func (d *Dialer) currentTime() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *Dialer) refreshCooldown() time.Duration {
	if d.minRefreshInterval > 0 {
		return d.minRefreshInterval
	}
	return defaultMinRefreshInterval
}

func (d *Dialer) acquireDir(dir string) (*dirHandle, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dir != nil && d.dir.path == dir {
		return d.dir.acquire(), d.gen
	}
	return nil, d.gen
}

// Close releases any cached directory FD held by the dialer.
func (d *Dialer) Close() {
	d.mu.Lock()
	old := d.dir
	d.dir = nil
	d.gen++
	d.mu.Unlock()
	if old != nil {
		old.release()
	}
}

// DialContext connects to the Unix domain socket at path, refreshing
// the socket directory FD through the Flatpak portal when needed.
func (d *Dialer) DialContext(ctx context.Context, path string) (net.Conn, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	h, gen := d.acquireDir(dir)
	if h != nil {
		if !fdDeleted(h.fd) {
			c, err := d.dialUnix(ctx, h.socketPath(base))
			if err == nil {
				h.release()
				return c, nil
			}
			if !fdDeleted(h.fd) {
				h.release()
				return nil, err
			}
		}
		h.release()

		newH, err := d.refresh(ctx, dir, gen)
		if err != nil {
			return nil, err
		}
		defer newH.release()
		return d.dialUnix(ctx, newH.socketPath(base))
	}

	sandboxed := d.sandboxed()
	if !dirOrphaned(dir, sandboxed) {
		c, err := d.dialUnix(ctx, path)
		if err == nil {
			return c, nil
		}
		if !sandboxed || !dirOrphaned(dir, sandboxed) {
			return nil, err
		}
	}

	if !sandboxed {
		return d.dialUnix(ctx, path)
	}

	newH, err := d.refresh(ctx, dir, gen)
	if err != nil {
		return nil, err
	}
	defer newH.release()
	return d.dialUnix(ctx, newH.socketPath(base))
}

func (d *Dialer) refresh(ctx context.Context, dir string, staleGen uint64) (*dirHandle, error) {
	d.refreshMu.Lock()
	defer d.refreshMu.Unlock()

	d.mu.Lock()
	if d.gen != staleGen && d.dir != nil && d.dir.path == dir && !fdDeleted(d.dir.fd) {
		h := d.dir.acquire()
		d.mu.Unlock()
		return h, nil
	}
	d.mu.Unlock()

	if !d.lastFail.IsZero() && d.currentTime().Sub(d.lastFail) < d.refreshCooldown() {
		return nil, d.lastFailErr
	}

	fd, err := d.fetchDir(ctx, dir)
	if err != nil {
		d.lastFail = d.currentTime()
		d.lastFailErr = err
		return nil, err
	}
	d.lastFail = time.Time{}
	d.lastFailErr = nil

	h := newDirHandle(dir, fd, 2) // 1 for d.dir, 1 for caller.
	d.mu.Lock()
	old := d.dir
	d.dir = h
	d.gen++
	d.mu.Unlock()
	if old != nil {
		old.release()
	}

	slog.Info("refreshed socket directory", "dir", dir)
	return h, nil
}

// dirOrphaned reports whether path leads to a deleted directory, or to
// nothing in a Flatpak sandbox, where a directory made later doesn't
// show up.
func dirOrphaned(path string, sandboxed bool) bool {
	if dirDeleted(path) {
		return true
	}
	_, err := os.Stat(path)
	return sandboxed && errors.Is(err, fs.ErrNotExist)
}

// dirDeleted reports whether path still leads to a directory that has
// been deleted. A directory that just doesn't exist doesn't count.
func dirDeleted(path string) bool {
	var st unix.Stat_t
	err := unix.Stat(path, &st)
	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Nlink == 0
}

// fdDeleted reports whether fd no longer refers to a live directory.
func fdDeleted(fd int) bool {
	var st unix.Stat_t
	err := unix.Fstat(fd, &st)
	return err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Nlink == 0
}
