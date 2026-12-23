package tsutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
	"tailscale.com/paths"
	"tailscale.com/safesocket"
)

const (
	socketHelperFlag = "--internal-send-socket-dir"
	socketHelperFD   = 3

	// Flags for org.freedesktop.portal.Flatpak.Spawn.
	flatpakSpawnLatestVersion uint32 = 1 << 1
	flatpakSpawnNoNetwork     uint32 = 1 << 3
	flatpakSpawnWatchBus      uint32 = 1 << 4

	defaultMinRefreshInterval = 2 * time.Second
	defaultRefreshTimeout     = 10 * time.Second

	flatpakPortalDest  = "org.freedesktop.portal.Flatpak"
	flatpakPortalPath  = dbus.ObjectPath("/org/freedesktop/portal/Flatpak")
	flatpakPortalIface = "org.freedesktop.portal.Flatpak"
)

// errHelperEOF reports that the spawned Flatpak helper exited without
// sending a status byte (for example, because the running app commit
// was pruned after a flatpak update).
var errHelperEOF = errors.New("socket helper exited without replying")

var defaultSocketResolver = newSocketResolver()

func init() {
	localClient.Dial = defaultSocketResolver.dial
}

// dirHandle holds a reference-counted directory FD opened in a fresh
// Flatpak sandbox so dials can reach the current tailscaled socket via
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
// socketResolver.mu so the cached handle has at least one live ref.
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

// socketResolver dials the tailscaled Unix socket, transparently
// recovering from a stale or missing /run/tailscale bind mount inside
// a Flatpak sandbox by fetching a fresh directory FD via the Flatpak
// portal.
type socketResolver struct {
	mu  sync.Mutex
	dir *dirHandle
	gen uint64

	refreshMu   sync.Mutex
	lastFail    time.Time
	lastFailErr error

	socketPath         func() string
	isSandboxed        func() bool
	fetchDirFD         func(ctx context.Context, dir string) (int, error)
	dialUnix           func(ctx context.Context, path string) (net.Conn, error)
	now                func() time.Time
	minRefreshInterval time.Duration
}

func newSocketResolver() *socketResolver {
	return &socketResolver{
		socketPath: func() string {
			if localClient.Socket != "" {
				return localClient.Socket
			}
			return paths.DefaultTailscaledSocket()
		},
		isSandboxed: sync.OnceValue(func() bool {
			_, err := os.Stat("/.flatpak-info")
			return err == nil
		}),
		fetchDirFD:         spawnFlatpakSocketDirFD,
		dialUnix:           safesocket.ConnectContext,
		now:                time.Now,
		minRefreshInterval: defaultMinRefreshInterval,
	}
}

func (r *socketResolver) acquireDir(dir string) (*dirHandle, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dir != nil && r.dir.path == dir {
		return r.dir.acquire(), r.gen
	}
	return nil, r.gen
}

func (r *socketResolver) close() {
	r.mu.Lock()
	old := r.dir
	r.dir = nil
	r.gen++
	r.mu.Unlock()
	if old != nil {
		old.release()
	}
}

func (r *socketResolver) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	if addr != "local-tailscaled.sock:80" {
		return nil, fmt.Errorf("unexpected URL address %q", addr)
	}

	sock := r.socketPath()
	dir := filepath.Dir(sock)
	base := filepath.Base(sock)

	h, gen := r.acquireDir(dir)
	if h != nil {
		if !fdDeleted(h.fd) {
			c, err := r.dialUnix(ctx, h.socketPath(base))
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

		newH, err := r.refresh(ctx, dir, gen)
		if err != nil {
			return nil, err
		}
		defer newH.release()
		return r.dialUnix(ctx, newH.socketPath(base))
	}

	sandboxed := r.isSandboxed()
	if !dirOrphaned(dir, sandboxed) {
		c, err := r.dialUnix(ctx, sock)
		if err == nil {
			return c, nil
		}
		if !sandboxed || !dirOrphaned(dir, sandboxed) {
			return nil, err
		}
	}

	if !sandboxed {
		return r.dialUnix(ctx, sock)
	}

	newH, err := r.refresh(ctx, dir, gen)
	if err != nil {
		return nil, err
	}
	defer newH.release()
	return r.dialUnix(ctx, newH.socketPath(base))
}

func (r *socketResolver) refresh(ctx context.Context, dir string, staleGen uint64) (*dirHandle, error) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()

	r.mu.Lock()
	if r.gen != staleGen && r.dir != nil && r.dir.path == dir && !fdDeleted(r.dir.fd) {
		h := r.dir.acquire()
		r.mu.Unlock()
		return h, nil
	}
	r.mu.Unlock()

	if !r.lastFail.IsZero() && r.now().Sub(r.lastFail) < r.minRefreshInterval {
		return nil, r.lastFailErr
	}

	fd, err := r.fetchDirFD(ctx, dir)
	if err != nil {
		r.lastFail = r.now()
		r.lastFailErr = err
		return nil, err
	}
	r.lastFail = time.Time{}
	r.lastFailErr = nil

	h := newDirHandle(dir, fd, 2) // 1 for r.dir, 1 for caller.
	r.mu.Lock()
	old := r.dir
	r.dir = h
	r.gen++
	r.mu.Unlock()
	if old != nil {
		old.release()
	}

	slog.Info("refreshed tailscaled socket directory", "dir", dir)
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

func spawnFlatpakSocketDirFD(ctx context.Context, dir string) (int, error) {
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline || time.Until(deadline) > defaultRefreshTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRefreshTimeout)
		defer cancel()
	}

	exe, err := os.Executable()
	if err != nil {
		exe = "trayscale"
	} else {
		exe = strings.TrimSuffix(exe, " (deleted)")
	}

	return spawnFlatpakSocketDirFDWithBus(ctx, "", exe, dir)
}

func spawnFlatpakSocketDirFDWithBus(ctx context.Context, busAddr, exe, dir string) (int, error) {
	flags := flatpakSpawnNoNetwork | flatpakSpawnWatchBus
	fd, err := spawnFlatpakSocketDirFDOnce(ctx, busAddr, exe, dir, flags)
	if err == nil {
		return fd, nil
	}

	var dbusErr dbus.Error
	if ctx.Err() == nil && (errors.Is(err, errHelperEOF) || errors.As(err, &dbusErr)) {
		return spawnFlatpakSocketDirFDOnce(ctx, busAddr, exe, dir, flags|flatpakSpawnLatestVersion)
	}
	return -1, err
}

func spawnFlatpakSocketDirFDOnce(ctx context.Context, busAddr, exe, dir string, flags uint32) (int, error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("socketpair: %w", err)
	}
	parentFD, childFD := pair[0], pair[1]

	childClosed := false
	closeChild := func() {
		if !childClosed {
			childClosed = true
			_ = unix.Close(childFD)
		}
	}
	defer closeChild()

	parentFile := os.NewFile(uintptr(parentFD), "socketpair")
	fc, err := net.FileConn(parentFile)
	_ = parentFile.Close()
	if err != nil {
		return -1, fmt.Errorf("wrap socketpair: %w", err)
	}
	defer fc.Close()

	uconn, ok := fc.(*net.UnixConn)
	if !ok {
		return -1, fmt.Errorf("socketpair returned %T, want *net.UnixConn", fc)
	}

	var conn *dbus.Conn
	if busAddr == "" {
		conn, err = dbus.ConnectSessionBus()
	} else {
		conn, err = dbus.Connect(busAddr)
	}
	if err != nil {
		return -1, fmt.Errorf("connect session bus: %w", err)
	}
	defer conn.Close()

	if !conn.SupportsUnixFDs() {
		return -1, errors.New("session bus does not support Unix FD passing")
	}

	cwd := []byte{0}
	argv := [][]byte{cstr(exe), cstr(socketHelperFlag), cstr(dir)}
	fds := map[uint32]dbus.UnixFD{socketHelperFD: dbus.UnixFD(childFD)}
	envs := map[string]string{}
	opts := map[string]dbus.Variant{}

	var pid uint32
	call := conn.Object(flatpakPortalDest, flatpakPortalPath).CallWithContext(
		ctx,
		flatpakPortalIface+".Spawn",
		0,
		cwd, argv, fds, envs, flags, opts,
	)
	err = call.Store(&pid)
	// Close the parent's copy of childFD immediately so ReadMsgUnix
	// sees EOF right away if the helper exits without replying.
	closeChild()
	if err != nil {
		return -1, fmt.Errorf("flatpak portal Spawn: %w", err)
	}

	stop := context.AfterFunc(ctx, func() {
		_ = uconn.SetReadDeadline(time.Now())
	})
	defer stop()

	return recvDirFD(uconn)
}

func cstr(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

func recvDirFD(uconn *net.UnixConn) (int, error) {
	buf := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := uconn.ReadMsgUnix(buf, oob)

	var fds []int
	if oobn > 0 {
		if msgs, parseErr := unix.ParseSocketControlMessage(oob[:oobn]); parseErr == nil {
			for _, msg := range msgs {
				parsed, fdErr := unix.ParseUnixRights(&msg)
				if fdErr != nil {
					continue
				}
				for _, fd := range parsed {
					unix.CloseOnExec(fd)
					fds = append(fds, fd)
				}
			}
		}
	}
	closeAll := func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}

	if err != nil {
		closeAll()
		if errors.Is(err, io.EOF) {
			return -1, errHelperEOF
		}
		return -1, err
	}
	if n == 0 {
		closeAll()
		return -1, errHelperEOF
	}
	if buf[0] != 0 {
		closeAll()
		return -1, fmt.Errorf("socket helper: %s", strings.TrimSpace(string(buf[1:n])))
	}
	if len(fds) != 1 {
		closeAll()
		return -1, fmt.Errorf("socket helper: expected 1 fd, got %d", len(fds))
	}
	if fdDeleted(fds[0]) {
		closeAll()
		return -1, errors.New("socket helper returned deleted directory")
	}
	return fds[0], nil
}

// MaybeRunSocketHelper handles the internal helper invocation spawned
// through org.freedesktop.portal.Flatpak.Spawn to obtain a fresh
// directory FD for the tailscaled socket. It returns (exitCode, true)
// if args invoked the helper mode.
func MaybeRunSocketHelper(args []string) (int, bool) {
	if len(args) == 2 && args[0] == socketHelperFlag {
		if err := sendSocketDirFD(socketHelperFD, args[1]); err != nil {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func sendSocketDirFD(sockFD int, dir string) error {
	defer unix.Close(sockFD)

	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err == nil {
		var st unix.Stat_t
		if fstatErr := unix.Fstat(fd, &st); fstatErr != nil {
			err = fstatErr
		} else if st.Nlink == 0 {
			err = errors.New("socket directory already deleted")
		}
		if err != nil {
			_ = unix.Close(fd)
		}
	}
	if err != nil {
		msg := err.Error()
		if len(msg) > 4095 {
			msg = msg[:4095]
		}
		payload := make([]byte, 1+len(msg))
		payload[0] = 1
		copy(payload[1:], msg)
		_ = unix.Sendmsg(sockFD, payload, nil, nil, 0)
		return err
	}
	defer unix.Close(fd)

	return unix.Sendmsg(sockFD, []byte{0}, unix.UnixRights(fd), nil, 0)
}
