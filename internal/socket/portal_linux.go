package socket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

type flatpakSpawnFlags uint32

const (
	socketHelperFlag = "--internal-send-socket-dir"
	socketHelperFD   = 3

	flatpakSpawnLatestVersion flatpakSpawnFlags = 1 << 1
	flatpakSpawnNoNetwork     flatpakSpawnFlags = 1 << 3
	flatpakSpawnWatchBus      flatpakSpawnFlags = 1 << 4

	defaultRefreshTimeout = 10 * time.Second

	flatpakPortalDest  = "org.freedesktop.portal.Flatpak"
	flatpakPortalPath  = dbus.ObjectPath("/org/freedesktop/portal/Flatpak")
	flatpakPortalIface = "org.freedesktop.portal.Flatpak"
)

var errHelperNoReply = errors.New("socket helper exited without replying")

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

func shouldRetryLatestFlatpakCommit(ctx context.Context, err error) bool {
	var dbusErr dbus.Error
	return ctx.Err() == nil && (errors.Is(err, errHelperNoReply) || errors.As(err, &dbusErr))
}

func spawnFlatpakSocketDirFDWithBus(ctx context.Context, busAddr, exe, dir string) (int, error) {
	flags := flatpakSpawnNoNetwork | flatpakSpawnWatchBus
	fd, err := spawnFlatpakSocketDirFDOnce(ctx, busAddr, exe, dir, flags)
	if err == nil {
		return fd, nil
	}
	if shouldRetryLatestFlatpakCommit(ctx, err) {
		return spawnFlatpakSocketDirFDOnce(ctx, busAddr, exe, dir, flags|flatpakSpawnLatestVersion)
	}
	return -1, err
}

func callPortalSpawn(ctx context.Context, conn *dbus.Conn, exe, dir string, childFD int, flags flatpakSpawnFlags) error {
	defer unix.Close(childFD)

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
		cwd, argv, fds, envs, uint32(flags), opts,
	)
	if err := call.Store(&pid); err != nil {
		return fmt.Errorf("flatpak portal Spawn: %w", err)
	}
	return nil
}

func spawnFlatpakSocketDirFDOnce(ctx context.Context, busAddr, exe, dir string, flags flatpakSpawnFlags) (int, error) {
	var conn *dbus.Conn
	var err error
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

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("socketpair: %w", err)
	}

	parentFile := os.NewFile(uintptr(pair[0]), "socketpair")
	fc, err := net.FileConn(parentFile)
	_ = parentFile.Close()
	if err != nil {
		_ = unix.Close(pair[1])
		return -1, fmt.Errorf("wrap socketpair: %w", err)
	}
	defer fc.Close()

	uconn, ok := fc.(*net.UnixConn)
	if !ok {
		_ = unix.Close(pair[1])
		return -1, fmt.Errorf("socketpair returned %T, want *net.UnixConn", fc)
	}

	if err := callPortalSpawn(ctx, conn, exe, dir, pair[1], flags); err != nil {
		return -1, err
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
			return -1, errHelperNoReply
		}
		return -1, err
	}
	if n == 0 {
		closeAll()
		return -1, errHelperNoReply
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

// MaybeRunHelper handles the internal helper invocation spawned
// through org.freedesktop.portal.Flatpak.Spawn to obtain a fresh
// directory FD for a socket. It returns (exitCode, true) if args
// invoked the helper mode.
func MaybeRunHelper(args []string) (int, bool) {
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
