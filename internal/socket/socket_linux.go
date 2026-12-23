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

type dirHandle struct {
	path string
	fd   int
	refs atomic.Int32
}

func newDirHandle(path string, fd int) *dirHandle {
	h := &dirHandle{path: path, fd: fd}
	h.refs.Store(1)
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

type dirCache struct {
	mu     sync.Mutex
	dir    *dirHandle
	gen    uint64
	closed bool
}

func (c *dirCache) acquire(dir string) (*dirHandle, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir != nil && c.dir.path == dir {
		c.dir.refs.Add(1)
		return c.dir, c.gen
	}
	return nil, c.gen
}

func (c *dirCache) acquireIfNewer(dir string, staleGen uint64) *dirHandle {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != staleGen && c.dir != nil && c.dir.path == dir && !fdDeleted(c.dir.fd) {
		c.dir.refs.Add(1)
		return c.dir
	}
	return nil
}

func (c *dirCache) replace(dir string, fd int) *dirHandle {
	h := newDirHandle(dir, fd)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return h
	}
	h.refs.Add(1)
	old := c.dir
	c.dir = h
	c.gen++
	c.mu.Unlock()
	if old != nil {
		old.release()
	}
	return h
}

func (c *dirCache) close() {
	c.mu.Lock()
	c.closed = true
	old := c.dir
	c.dir = nil
	c.gen++
	c.mu.Unlock()
	if old != nil {
		old.release()
	}
}

// Dialer dials Unix domain sockets and, inside a Flatpak sandbox on
// Linux, transparently recovers when a bind-mounted socket directory
// has been deleted or was absent at launch by obtaining a fresh
// directory FD via org.freedesktop.portal.Flatpak.Spawn.
type Dialer struct {
	// Dial connects to a Unix socket at path. If nil, net.Dialer is used.
	Dial func(ctx context.Context, path string) (net.Conn, error)

	cache dirCache

	refreshMu   sync.Mutex
	lastFail    time.Time
	lastFailErr error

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

// Close releases any cached directory FD held by the dialer.
func (d *Dialer) Close() {
	d.cache.close()
}

// DialContext connects to the Unix domain socket at path, refreshing
// the socket directory FD through the Flatpak portal when needed.
func (d *Dialer) DialContext(ctx context.Context, path string) (net.Conn, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	h, gen := d.cache.acquire(dir)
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

	if h := d.cache.acquireIfNewer(dir, staleGen); h != nil {
		return h, nil
	}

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

	h := d.cache.replace(dir, fd)
	slog.Info("refreshed socket directory", "dir", dir)
	return h, nil
}

func dirOrphaned(path string, sandboxed bool) bool {
	if dirDeleted(path) {
		return true
	}
	_, err := os.Stat(path)
	return sandboxed && errors.Is(err, fs.ErrNotExist)
}

func dirDeleted(path string) bool {
	var st unix.Stat_t
	err := unix.Stat(path, &st)
	return err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Nlink == 0
}

func fdDeleted(fd int) bool {
	var st unix.Stat_t
	err := unix.Fstat(fd, &st)
	return err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Nlink == 0
}
