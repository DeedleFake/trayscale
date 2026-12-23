package socket

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	if code, ok := MaybeRunHelper(os.Args[1:]); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func openDeletedDir(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.Mkdir(dir, 0o755))
	f, err := os.Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	require.NoError(t, os.Remove(dir))
	return fmt.Sprintf("/proc/self/fd/%d", f.Fd())
}

func TestDirDeleted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tailscale")
	require.False(t, dirDeleted(dir), "missing directory")

	require.NoError(t, os.Mkdir(dir, 0o755))
	require.False(t, dirDeleted(dir), "existing directory")

	f, err := os.Open(dir)
	require.NoError(t, err)
	defer f.Close()
	held := fmt.Sprintf("/proc/self/fd/%d", f.Fd())
	require.False(t, dirDeleted(held), "held directory before it's deleted")
	require.False(t, fdDeleted(int(f.Fd())), "open fd before it's deleted")

	require.NoError(t, os.Remove(dir))
	require.True(t, dirDeleted(held), "held directory after it's deleted")
	require.True(t, fdDeleted(int(f.Fd())), "open fd after it's deleted")

	require.NoError(t, os.Mkdir(dir, 0o755))
	require.False(t, dirDeleted(dir), "new directory")
	require.True(t, dirDeleted(held), "held directory after a new one is made")
}

func TestDirOrphaned(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	require.False(t, dirOrphaned(dir, true), "existing directory in a sandbox")
	require.True(t, dirOrphaned(missing, true), "missing directory in a sandbox")
	require.False(t, dirOrphaned(missing, false), "missing directory outside of a sandbox")
}

func newUnixConnPair(t *testing.T) (*net.UnixConn, int) {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	require.NoError(t, err)

	pf := os.NewFile(uintptr(pair[0]), "parent")
	fc, err := net.FileConn(pf)
	require.NoError(t, pf.Close())
	require.NoError(t, err)
	t.Cleanup(func() { _ = fc.Close() })

	return fc.(*net.UnixConn), pair[1]
}

func TestSocketHelperRoundTrip(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		sockPath := filepath.Join(dir, "tailscaled.sock")
		ln, err := net.Listen("unix", sockPath)
		require.NoError(t, err)
		defer ln.Close()

		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = c.Write([]byte("ok"))
		}()

		parent, childFD := newUnixConnPair(t)
		errc := make(chan error, 1)
		go func() {
			errc <- sendSocketDirFD(childFD, dir)
		}()

		fd, err := recvDirFD(parent)
		require.NoError(t, err)
		defer unix.Close(fd)
		require.NoError(t, <-errc)

		c, err := net.Dial("unix", fmt.Sprintf("/proc/self/fd/%d/tailscaled.sock", fd))
		require.NoError(t, err)
		defer c.Close()
		got, err := io.ReadAll(c)
		require.NoError(t, err)
		require.Equal(t, "ok", string(got))
	})

	t.Run("missing dir", func(t *testing.T) {
		parent, childFD := newUnixConnPair(t)
		missing := filepath.Join(t.TempDir(), "missing")
		errc := make(chan error, 1)
		go func() {
			errc <- sendSocketDirFD(childFD, missing)
		}()

		_, err := recvDirFD(parent)
		require.ErrorContains(t, err, "socket helper:")
		require.Error(t, <-errc)
	})

	t.Run("deleted dir", func(t *testing.T) {
		held := openDeletedDir(t, filepath.Join(t.TempDir(), "gone"))
		parent, childFD := newUnixConnPair(t)
		errc := make(chan error, 1)
		go func() {
			errc <- sendSocketDirFD(childFD, held)
		}()

		_, err := recvDirFD(parent)
		require.ErrorContains(t, err, "socket directory already deleted")
		require.Error(t, <-errc)
	})

	t.Run("eof", func(t *testing.T) {
		parent, childFD := newUnixConnPair(t)
		require.NoError(t, unix.Close(childFD))
		_, err := recvDirFD(parent)
		require.ErrorIs(t, err, errHelperNoReply)
	})
}

func startPingServer(t *testing.T, dir, reply string) *http.Server {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(dir, "tailscaled.sock"))
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, reply)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func httpGetVia(t *testing.T, d *Dialer, sockPath string) string {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, sockPath)
		},
	}}
	resp, err := client.Get("http://local-tailscaled.sock/ping")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

func TestDialerRecoversStaleDir(t *testing.T) {
	base := t.TempDir()
	held1Sock := filepath.Join(openDeletedDir(t, filepath.Join(base, "dir1")), "tailscaled.sock")

	dir2 := filepath.Join(base, "dir2")
	require.NoError(t, os.Mkdir(dir2, 0o755))
	srv2 := startPingServer(t, dir2, "server2")

	dir3 := filepath.Join(base, "dir3")
	require.NoError(t, os.Mkdir(dir3, 0o755))
	_ = startPingServer(t, dir3, "server3")

	dirs := []string{dir2, dir3}
	var fetches atomic.Int32
	d := &Dialer{
		isSandboxed: func() bool { return true },
		fetchDirFD: func(ctx context.Context, dir string) (int, error) {
			i := int(fetches.Add(1)) - 1
			require.Less(t, i, len(dirs))
			return unix.Open(dirs[i], unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		},
	}
	defer d.Close()

	require.Equal(t, "server2", httpGetVia(t, d, held1Sock))
	require.Equal(t, int32(1), fetches.Load())

	require.Equal(t, "server2", httpGetVia(t, d, held1Sock))
	require.Equal(t, int32(1), fetches.Load())

	require.NoError(t, srv2.Close())
	_ = os.Remove(filepath.Join(dir2, "tailscaled.sock"))
	require.NoError(t, os.Remove(dir2))

	require.Equal(t, "server3", httpGetVia(t, d, held1Sock))
	require.Equal(t, int32(2), fetches.Load())
}

func TestDialerSingleflightAndCooldown(t *testing.T) {
	base := t.TempDir()
	missingSock := filepath.Join(base, "missing", "tailscaled.sock")

	t.Run("unsandboxed missing dir does not refresh", func(t *testing.T) {
		var fetches atomic.Int32
		d := &Dialer{
			isSandboxed: func() bool { return false },
			fetchDirFD: func(ctx context.Context, dir string) (int, error) {
				fetches.Add(1)
				return -1, errors.New("should not be called")
			},
		}
		defer d.Close()
		_, err := d.DialContext(t.Context(), missingSock)
		require.Error(t, err)
		require.Equal(t, int32(0), fetches.Load())
	})

	t.Run("concurrent dials share one refresh", func(t *testing.T) {
		dir := filepath.Join(base, "live")
		require.NoError(t, os.Mkdir(dir, 0o755))
		_ = startPingServer(t, dir, "ok")

		var fetches atomic.Int32
		entered := make(chan struct{})
		release := make(chan struct{})

		d := &Dialer{
			isSandboxed: func() bool { return true },
			fetchDirFD: func(ctx context.Context, _ string) (int, error) {
				if fetches.Add(1) == 1 {
					close(entered)
					<-release
				}
				return unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			},
		}
		defer d.Close()

		const n = 5
		var wg sync.WaitGroup
		results := make(chan string, n)
		for range n {
			wg.Go(func() {
				results <- httpGetVia(t, d, missingSock)
			})
		}

		<-entered
		time.Sleep(30 * time.Millisecond)
		close(release)
		wg.Wait()
		close(results)

		require.Equal(t, int32(1), fetches.Load())
		for got := range results {
			require.Equal(t, "ok", got)
		}
	})

	t.Run("failure cooldown throttles retries", func(t *testing.T) {
		dir := filepath.Join(base, "recovered")
		require.NoError(t, os.Mkdir(dir, 0o755))
		_ = startPingServer(t, dir, "after-cooldown")

		var mu sync.Mutex
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var fetches int
		errDown := errors.New("portal unavailable")

		d := &Dialer{
			isSandboxed: func() bool { return true },
			now: func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return now
			},
			fetchDirFD: func(ctx context.Context, _ string) (int, error) {
				mu.Lock()
				fetches++
				n := fetches
				mu.Unlock()
				if n == 1 {
					return -1, errDown
				}
				return unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			},
		}
		defer d.Close()

		_, err := d.DialContext(t.Context(), missingSock)
		require.ErrorIs(t, err, errDown)
		_, err = d.DialContext(t.Context(), missingSock)
		require.ErrorIs(t, err, errDown)
		require.Equal(t, 1, fetches)

		mu.Lock()
		now = now.Add(defaultMinRefreshInterval)
		mu.Unlock()
		require.Equal(t, "after-cooldown", httpGetVia(t, d, missingSock))
		require.Equal(t, 2, fetches)
	})
}

type fakeFlatpakPortal struct {
	t      *testing.T
	handle func(cwd []byte, argv [][]byte, fds map[uint32]dbus.UnixFD, envs map[string]string, flags flatpakSpawnFlags, opts map[string]dbus.Variant) (uint32, *dbus.Error)
}

func startFakeFlatpakPortal(t *testing.T, portal *fakeFlatpakPortal) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "bus")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			go serveFakePortalConn(t, c, portal)
		}
	}()
	return "unix:path=" + sockPath
}

type dbusReader struct {
	b   []byte
	pos int
}

func (r *dbusReader) align(n int) {
	if rem := r.pos % n; rem != 0 {
		r.pos += n - rem
	}
}

func (r *dbusReader) byte() byte {
	v := r.b[r.pos]
	r.pos++
	return v
}

func (r *dbusReader) u32(order binary.ByteOrder) uint32 {
	r.align(4)
	v := order.Uint32(r.b[r.pos : r.pos+4])
	r.pos += 4
	return v
}

func (r *dbusReader) str(order binary.ByteOrder) string {
	n := int(r.u32(order))
	s := string(r.b[r.pos : r.pos+n])
	r.pos += n + 1
	return s
}

func (r *dbusReader) bytes(order binary.ByteOrder) []byte {
	n := int(r.u32(order))
	out := append([]byte(nil), r.b[r.pos:r.pos+n]...)
	r.pos += n
	return out
}

func (r *dbusReader) sig() string {
	n := int(r.byte())
	s := string(r.b[r.pos : r.pos+n])
	r.pos += n + 1
	return s
}

func readDBusMsg(c *net.UnixConn) (msgType byte, serial uint32, member, sig string, body []byte, fds []int, err error) {
	oob := make([]byte, unix.CmsgSpace(4*8))
	hdr := make([]byte, 16)
	read := 0
	for read < len(hdr) {
		n, oobn, _, _, rerr := c.ReadMsgUnix(hdr[read:], oob)
		if oobn > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				if parsed, ferr := unix.ParseUnixRights(&m); ferr == nil {
					fds = append(fds, parsed...)
				}
			}
		}
		if rerr != nil {
			for _, fd := range fds {
				_ = unix.Close(fd)
			}
			return 0, 0, "", "", nil, nil, rerr
		}
		read += n
	}

	var order binary.ByteOrder = binary.LittleEndian
	if hdr[0] == 'B' {
		order = binary.BigEndian
	}
	msgType = hdr[1]
	bodyLen := int(order.Uint32(hdr[4:8]))
	serial = order.Uint32(hdr[8:12])
	hdrFieldsLen := int(order.Uint32(hdr[12:16]))
	paddedHdrLen := hdrFieldsLen
	if rem := paddedHdrLen % 8; rem != 0 {
		paddedHdrLen += 8 - rem
	}

	rest := make([]byte, paddedHdrLen+bodyLen)
	read = 0
	for read < len(rest) {
		n, oobn, _, _, rerr := c.ReadMsgUnix(rest[read:], oob)
		if oobn > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				if parsed, ferr := unix.ParseUnixRights(&m); ferr == nil {
					fds = append(fds, parsed...)
				}
			}
		}
		if rerr != nil {
			for _, fd := range fds {
				_ = unix.Close(fd)
			}
			return 0, 0, "", "", nil, nil, rerr
		}
		read += n
	}

	hr := dbusReader{b: rest[:hdrFieldsLen]}
	for hr.pos < hdrFieldsLen {
		hr.align(8)
		code := hr.byte()
		fsig := hr.sig()
		switch fsig {
		case "s", "o":
			val := hr.str(order)
			if code == 3 {
				member = val
			}
		case "g":
			val := hr.sig()
			if code == 8 {
				sig = val
			}
		case "u":
			_ = hr.u32(order)
		default:
			for _, fd := range fds {
				_ = unix.Close(fd)
			}
			return 0, 0, "", "", nil, nil, fmt.Errorf("unexpected header field %d sig %q", code, fsig)
		}
	}

	return msgType, serial, member, sig, rest[paddedHdrLen:], fds, nil
}

func decodeSpawnBody(t *testing.T, body []byte, rawFDs []int) ([]byte, [][]byte, map[uint32]dbus.UnixFD, map[string]string, flatpakSpawnFlags, map[string]dbus.Variant) {
	t.Helper()
	order := binary.LittleEndian
	r := dbusReader{b: body}
	cwd := r.bytes(order)

	argvLen := int(r.u32(order))
	argvEnd := r.pos + argvLen
	var argv [][]byte
	for r.pos < argvEnd {
		argv = append(argv, r.bytes(order))
	}

	fdsLen := int(r.u32(order))
	r.align(8)
	fdsEnd := r.pos + fdsLen
	fds := make(map[uint32]dbus.UnixFD)
	for r.pos < fdsEnd {
		r.align(8)
		k := r.u32(order)
		idx := int(r.u32(order))
		require.Less(t, idx, len(rawFDs))
		fds[k] = dbus.UnixFD(rawFDs[idx])
	}

	envsLen := int(r.u32(order))
	r.align(8)
	envsEnd := r.pos + envsLen
	envs := make(map[string]string)
	for r.pos < envsEnd {
		r.align(8)
		k := r.str(order)
		envs[k] = r.str(order)
	}

	flags := flatpakSpawnFlags(r.u32(order))
	optsLen := int(r.u32(order))
	r.align(8)
	require.Zero(t, optsLen)
	return cwd, argv, fds, envs, flags, map[string]dbus.Variant{}
}

func writeDBusReply(c *net.UnixConn, msgType dbus.Type, replySerial uint32, errName string, sig string, body ...any) error {
	msg := &dbus.Message{
		Type: msgType,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldReplySerial: dbus.MakeVariant(replySerial),
		},
		Body: body,
	}
	if errName != "" {
		msg.Headers[dbus.FieldErrorName] = dbus.MakeVariant(errName)
	}
	if sig != "" {
		msg.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.ParseSignatureMust(sig))
	}
	var buf bytes.Buffer
	if err := msg.EncodeTo(&buf, binary.LittleEndian); err != nil {
		return err
	}
	_, err := c.Write(buf.Bytes())
	return err
}

func readAuthLine(c *net.UnixConn) (string, error) {
	var line []byte
	var b [1]byte
	for {
		if _, err := c.Read(b[:]); err != nil {
			return "", err
		}
		if b[0] == '\n' {
			return string(bytes.TrimRight(line, "\r")), nil
		}
		line = append(line, b[0])
	}
}

func handleDBusExternalAuth(c *net.UnixConn) error {
	var nul [1]byte
	if _, err := io.ReadFull(c, nul[:]); err != nil {
		return err
	}
	for {
		line, err := readAuthLine(c)
		if err != nil {
			return err
		}
		switch {
		case line == "AUTH":
			_, _ = io.WriteString(c, "REJECTED EXTERNAL\r\n")
		case len(line) >= 13 && line[:13] == "AUTH EXTERNAL":
			_, _ = io.WriteString(c, "OK 00000000000000000000000000000000\r\n")
		case line == "NEGOTIATE_UNIX_FD":
			_, _ = io.WriteString(c, "AGREE_UNIX_FD\r\n")
		case line == "BEGIN":
			return nil
		default:
			_, _ = io.WriteString(c, "ERROR\r\n")
		}
	}
}

func serveFakePortalConn(t *testing.T, c *net.UnixConn, portal *fakeFlatpakPortal) {
	defer c.Close()

	if err := handleDBusExternalAuth(c); err != nil {
		return
	}

	for {
		_, serial, member, sig, body, rawFDs, err := readDBusMsg(c)
		if err != nil {
			return
		}
		switch member {
		case "Hello":
			_ = writeDBusReply(c, dbus.TypeMethodReply, serial, "", "s", ":1.1")
		case "Spawn":
			require.Equal(t, "ayaaya{uh}a{ss}ua{sv}", sig)
			cwd, argv, fds, envs, flags, opts := decodeSpawnBody(t, body, rawFDs)
			pid, derr := portal.handle(cwd, argv, fds, envs, flags, opts)
			if derr != nil {
				_ = writeDBusReply(c, dbus.TypeError, serial, derr.Name, "s", derr.Error())
			} else {
				_ = writeDBusReply(c, dbus.TypeMethodReply, serial, "", "u", pid)
			}
		default:
			for _, fd := range rawFDs {
				_ = unix.Close(fd)
			}
		}
	}
}

func decodeCStr(t *testing.T, b []byte) string {
	t.Helper()
	require.NotEmpty(t, b)
	require.Equal(t, byte(0), b[len(b)-1], "expected NUL-terminated byte string")
	return string(b[:len(b)-1])
}

func TestSpawnFlatpakPortal(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)

	dir := t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(dir, "tailscaled.sock"))
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("portal-ok"))
			_ = c.Close()
		}
	}()

	execHelper := func(t *testing.T, argv [][]byte, fds map[uint32]dbus.UnixFD) uint32 {
		t.Helper()
		rawFD, ok := fds[socketHelperFD]
		require.True(t, ok, "expected fd 3 in Spawn fds map")
		sockFile := os.NewFile(uintptr(rawFD), "helper-sock")
		defer sockFile.Close()

		args := make([]string, len(argv))
		for i, a := range argv {
			args[i] = decodeCStr(t, a)
		}
		require.Equal(t, []string{exe, socketHelperFlag, dir}, args)

		child := exec.Command(args[0], args[1:]...)
		child.ExtraFiles = []*os.File{sockFile}
		require.NoError(t, child.Start())
		t.Cleanup(func() { _ = child.Wait() })
		return uint32(child.Process.Pid)
	}

	assertDirConnects := func(t *testing.T, fd int) {
		t.Helper()
		defer unix.Close(fd)
		c, err := net.Dial("unix", fmt.Sprintf("/proc/self/fd/%d/tailscaled.sock", fd))
		require.NoError(t, err)
		defer c.Close()
		got, err := io.ReadAll(c)
		require.NoError(t, err)
		require.Equal(t, "portal-ok", string(got))
	}

	t.Run("normal spawn", func(t *testing.T) {
		var calls atomic.Int32
		addr := startFakeFlatpakPortal(t, &fakeFlatpakPortal{
			t: t,
			handle: func(cwd []byte, argv [][]byte, fds map[uint32]dbus.UnixFD, envs map[string]string, flags flatpakSpawnFlags, opts map[string]dbus.Variant) (uint32, *dbus.Error) {
				calls.Add(1)
				require.Equal(t, []byte{0}, cwd)
				require.Equal(t, flatpakSpawnNoNetwork|flatpakSpawnWatchBus, flags)
				return execHelper(t, argv, fds), nil
			},
		})

		fd, err := spawnFlatpakSocketDirFDWithBus(t.Context(), addr, exe, dir)
		require.NoError(t, err)
		require.Equal(t, int32(1), calls.Load())
		assertDirConnects(t, fd)
	})

	t.Run("retries with LATEST_VERSION on EOF", func(t *testing.T) {
		var calls atomic.Int32
		addr := startFakeFlatpakPortal(t, &fakeFlatpakPortal{
			t: t,
			handle: func(cwd []byte, argv [][]byte, fds map[uint32]dbus.UnixFD, envs map[string]string, flags flatpakSpawnFlags, opts map[string]dbus.Variant) (uint32, *dbus.Error) {
				if calls.Add(1) == 1 {
					require.Zero(t, flags&flatpakSpawnLatestVersion)
					if rawFD, ok := fds[socketHelperFD]; ok {
						_ = unix.Close(int(rawFD))
					}
					return 1, nil
				}
				require.NotZero(t, flags&flatpakSpawnLatestVersion)
				return execHelper(t, argv, fds), nil
			},
		})

		fd, err := spawnFlatpakSocketDirFDWithBus(t.Context(), addr, exe, dir)
		require.NoError(t, err)
		require.Equal(t, int32(2), calls.Load())
		assertDirConnects(t, fd)
	})

	t.Run("retries with LATEST_VERSION on dbus error", func(t *testing.T) {
		var calls atomic.Int32
		addr := startFakeFlatpakPortal(t, &fakeFlatpakPortal{
			t: t,
			handle: func(cwd []byte, argv [][]byte, fds map[uint32]dbus.UnixFD, envs map[string]string, flags flatpakSpawnFlags, opts map[string]dbus.Variant) (uint32, *dbus.Error) {
				if calls.Add(1) == 1 {
					require.Zero(t, flags&flatpakSpawnLatestVersion)
					if rawFD, ok := fds[socketHelperFD]; ok {
						_ = unix.Close(int(rawFD))
					}
					return 0, dbus.MakeFailedError(errors.New("commit not found"))
				}
				require.NotZero(t, flags&flatpakSpawnLatestVersion)
				return execHelper(t, argv, fds), nil
			},
		})

		fd, err := spawnFlatpakSocketDirFDWithBus(t.Context(), addr, exe, dir)
		require.NoError(t, err)
		require.Equal(t, int32(2), calls.Load())
		assertDirConnects(t, fd)
	})
}

func TestDialerCloseDuringRefreshDoesNotLeakFD(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(t.TempDir(), "missing", "tailscaled.sock")

	entered := make(chan struct{})
	release := make(chan struct{})
	var fetches atomic.Int32
	var fetchedFD atomic.Int32

	d := &Dialer{
		isSandboxed: func() bool { return true },
		Dial: func(ctx context.Context, path string) (net.Conn, error) {
			var st unix.Stat_t
			if err := unix.Fstat(int(fetchedFD.Load()), &st); err != nil {
				return nil, fmt.Errorf("fetched fd not open during dial: %w", err)
			}
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		},
		fetchDirFD: func(ctx context.Context, _ string) (int, error) {
			if fetches.Add(1) == 1 {
				close(entered)
				<-release
			}
			fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
			if err != nil {
				return -1, err
			}
			fetchedFD.Store(int32(fd))
			return fd, nil
		},
	}

	dialDone := make(chan error, 1)
	go func() {
		conn, err := d.DialContext(t.Context(), sockPath)
		if conn != nil {
			_ = conn.Close()
		}
		dialDone <- err
	}()

	<-entered
	d.Close()
	close(release)

	require.NoError(t, <-dialDone)
	var st unix.Stat_t
	require.ErrorIs(t, unix.Fstat(int(fetchedFD.Load()), &st), unix.EBADF)
	d.cache.mu.Lock()
	require.Nil(t, d.cache.dir)
	d.cache.mu.Unlock()

	conn, err := d.DialContext(t.Context(), sockPath)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.Equal(t, int32(2), fetches.Load())
	require.ErrorIs(t, unix.Fstat(int(fetchedFD.Load()), &st), unix.EBADF)
	d.cache.mu.Lock()
	require.Nil(t, d.cache.dir)
	d.cache.mu.Unlock()
}
