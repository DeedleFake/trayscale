package giofs

// Explores every sequence of context cancellation, reads, and closes up
// to the bound against the real Cancellable, StreamReader, Reader,
// dirReader, and the fs.File that gioFS.Open returns, on a scratch
// directory. The harness takes two references of its own on every
// GObject it watches, so that one release too many shows as a count of
// 1 instead of freeing the object, and reads each count from the
// GObject's ref_count field. After each step it waits up to two seconds
// for context.AfterFunc callbacks and the directory reader's goroutine
// to finish. Run by .agents/skills/verify-giofs/scripts/check-giofs.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/gobject"
)

// fvRefs reads a GObject's ref_count, which follows its GTypeInstance's
// class pointer.
func fvRefs(p uintptr) uint32 {
	return atomic.LoadUint32((*uint32)(unsafe.Pointer(p + unsafe.Sizeof(uintptr(0)))))
}

// fvHarnessRefs is how many references the harness holds on each
// watched object.
const fvHarnessRefs = 2

// fvGoroutineGrace is how long the harness waits for a goroutine's last
// release that nothing signals.
const fvGoroutineGrace = 50 * time.Millisecond

type fvWatched struct {
	name string
	ptr  uintptr
	// want is the count the code should leave once it has released it.
	want uint32
	// owned is true while the code under test may still hold it.
	owned bool
}

type fvGioWorld struct {
	props  *fvProps
	dir    string
	ctx    context.Context
	cancel context.CancelFunc
	done   bool

	c       *gio.Cancellable
	release func()
	freed   int // release calls
	// releasedLive is true if release came before the context was done.
	releasedLive bool

	r       *StreamReader
	rClosed int
	rErr    error

	f       *file
	fClosed int
	fIsDir  bool

	d       io.ReadCloser
	dClosed bool
	dRoot   *gio.FileBase

	watched []*fvWatched
}

var fvGioOps = []string{
	"the context is cancelled",
	"Cancellable is called",
	"release is called",
	"Reader opens a file",
	"the reader reads",
	"the reader is closed",
	"the FS opens a file",
	"the FS opens a directory",
	"the FS file is closed",
	"Reader opens a directory",
	"the directory reader is closed",
}

func (w *fvGioWorld) watch(name string, ptr uintptr) {
	o := gobject.ObjectNewFromInternalPtr(ptr)
	for range fvHarnessRefs {
		o.Ref()
	}
	// The count the code holds now is released by the code.
	w.watched = append(w.watched, &fvWatched{name: name, ptr: ptr, want: fvHarnessRefs, owned: true})
}

func (w *fvGioWorld) find(name string) *fvWatched {
	for _, o := range w.watched {
		if o.name == name {
			return o
		}
	}
	return nil
}

// settle waits up to two seconds for ok.
func fvSettle(ok func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}

func (w *fvGioWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	switch op {
	case "the context is cancelled":
		if w.done {
			return
		}
		w.cancel()
		w.done = true
	case "Cancellable is called":
		if w.c != nil {
			return
		}
		w.c, w.release = Cancellable(w.ctx)
		w.watch("Cancellable", w.c.GoPointer())
	case "release is called":
		if w.c == nil || w.freed > 0 {
			return
		}
		w.release()
		w.freed++
		w.releasedLive = !w.done
		w.find("Cancellable").owned = false
	case "Reader opens a file":
		if w.r != nil {
			return
		}
		root := gio.FileNewForPath(filepath.Join(w.dir, "data"))
		rc, _, _, err := Reader(w.ctx, root)
		gobject.ObjectNewFromInternalPtr(root.GoPointer()).Unref()
		if err != nil {
			p.check("OpenWhileLive", w.done, "Reader of a file failed before the context was done: %v\n%v", err, trace)
			return
		}
		w.r = rc.(*StreamReader)
		w.watch("the reader's stream", w.r.s.GoPointer())
		w.watch("the reader's Cancellable", w.r.c.GoPointer())
	case "the reader reads":
		if w.r == nil || w.rClosed > 0 {
			return
		}
		if w.done {
			// context.AfterFunc cancels on its own goroutine, so a read
			// right after the context is done can still succeed.
			p.check("CancelReachesGIO", fvSettle(w.r.c.IsCancelled),
				"the context is done, but the reader's GCancellable was never cancelled\n%v", trace)
		}
		_, err := w.r.Read(make([]byte, 4))
		if w.done {
			p.check("CancelReachesGIO", err != nil && !errors.Is(err, io.EOF),
				"a read after the context was done returned %v\n%v", err, trace)
		} else {
			p.check("CancelReachesGIO", err == nil || errors.Is(err, io.EOF),
				"a read before the context was done returned %v\n%v", err, trace)
		}
	case "the reader is closed":
		if w.r == nil {
			return
		}
		err := w.r.Close()
		w.rClosed++
		if w.rClosed > 1 {
			p.check("CloseTwiceIsNoop", err == nil, "a second Close of the reader returned %v\n%v", err, trace)
		}
		w.find("the reader's stream").owned = false
		w.find("the reader's Cancellable").owned = false
	case "the FS opens a file", "the FS opens a directory":
		if w.f != nil {
			return
		}
		name := "data"
		if op == "the FS opens a directory" {
			name = "sub"
		}
		root := gio.FileNewForPath(w.dir)
		ff, err := New(w.ctx, root).Open(name)
		gobject.ObjectNewFromInternalPtr(root.GoPointer()).Unref()
		if err != nil {
			p.check("OpenWhileLive", w.done, "gioFS.Open(%q) failed before the context was done: %v\n%v", name, err, trace)
			return
		}
		w.f = ff.(*file)
		w.fIsDir = name == "sub"
		p.check("OpenWhileLive", (w.f.children != nil) == w.fIsDir && (w.f.stream != nil) == !w.fIsDir,
			"gioFS.Open(%q) gave children = %v and stream = %v\n%v", name, w.f.children != nil, w.f.stream != nil, trace)
		w.watch("the FS file's GFile", w.f.file.GoPointer())
		w.watch("the FS file's Cancellable", w.f.c.GoPointer())
		// A GFileEnumerator holds its directory's GFile, so the
		// GFile's count coming back shows the enumerator was freed;
		// watching the enumerator itself would keep it alive.
		if w.f.stream != nil {
			w.watch("the FS file's stream", w.f.stream.s.GoPointer())
		}
	case "the FS file is closed":
		if w.f == nil {
			return
		}
		err := w.f.Close()
		w.fClosed++
		if w.fClosed > 1 {
			p.check("CloseTwiceIsNoop", err == nil, "a second Close of an FS file returned %v\n%v", err, trace)
		}
		for _, o := range w.watched {
			if strings.HasPrefix(o.name, "the FS file's") {
				o.owned = false
			}
		}
		_, rerr := w.f.Read(make([]byte, 1))
		_, derr := w.f.ReadDir(1)
		p.check("ClosedFileRefuses", errors.Is(rerr, fs_ErrInvalid) && errors.Is(derr, fs_ErrInvalid),
			"after Close, Read returned %v and ReadDir %v\n%v", rerr, derr, trace)
	case "Reader opens a directory":
		if w.d != nil {
			return
		}
		w.dRoot = gio.FileNewForPath(filepath.Join(w.dir, "sub"))
		w.watch("the directory", w.dRoot.GoPointer())
		// The harness's own reference from FileNewForPath is dropped
		// below; the watch's two stay.
		gobject.ObjectNewFromInternalPtr(w.dRoot.GoPointer()).Unref()
		w.find("the directory").owned = false
		rc, _, _, err := Reader(w.ctx, w.dRoot)
		if err != nil {
			p.check("OpenWhileLive", w.done, "Reader of a directory failed before the context was done: %v\n%v", err, trace)
			return
		}
		w.d = rc
		w.find("the directory").owned = true
	case "the directory reader is closed":
		if w.d == nil || w.dClosed {
			return
		}
		w.d.Close()
		w.dClosed = true
		w.find("the directory").owned = false
	}

	for _, o := range w.watched {
		if o.owned {
			n := fvRefs(o.ptr)
			// The directory reader's goroutine can finish and drop
			// its reference at any time, so only a count below the
			// harness's own is wrong here.
			p.check("NoOverRelease", n >= fvHarnessRefs,
				"%v has %d of the harness's %d references left while the code may still hold it, so the code released one it didn't own\n%v", o.name, n, fvHarnessRefs, trace)
			continue
		}
		var n uint32
		settled := fvSettle(func() bool { n = fvRefs(o.ptr); return n <= o.want })
		if o.name == "the directory" {
			// dirReader's goroutine drops its reference after the
			// reader sees the pipe close, so give one too many a moment
			// to show.
			time.Sleep(fvGoroutineGrace)
			n = fvRefs(o.ptr)
		}
		p.check("NoOverRelease", n >= o.want,
			"%v has %d references after the code released it, %d fewer than it took\n%v", o.name, n, o.want-n, trace)
		p.check("RefsReleased", settled,
			"%v still has %d references from the code after it was released\n%v", o.name, n-o.want, trace)
	}
	if w.c != nil && w.done && w.freed == 0 {
		p.check("CancelReachesGIO", fvSettle(w.c.IsCancelled),
			"the context is done, but the GCancellable was never cancelled\n%v", trace)
	}
	if w.c != nil && w.freed > 0 && w.releasedLive {
		// A release before the context is done stops the AfterFunc,
		// so nothing touches the GCancellable after release.
		if w.done {
			time.Sleep(fvGoroutineGrace)
		}
		p.check("ReleaseStopsCancel", !w.c.IsCancelled(),
			"the GCancellable was cancelled after it was released before the context was done\n%v", trace)
	}
}

var fs_ErrInvalid = os.ErrInvalid

func (w *fvGioWorld) fingerprint() string {
	var b strings.Builder
	fmt.Fprintf(&b, "done=%v c=%v freed=%d live=%v r=%v rc=%d f=%v fdir=%v fc=%d d=%v dc=%v", w.done, w.c != nil, w.freed, w.releasedLive, w.r != nil, min(w.rClosed, 2), w.f != nil, w.fIsDir, min(w.fClosed, 2), w.d != nil, w.dClosed)
	return b.String()
}

// finish releases everything the code still owns, then the harness's
// own references.
func (w *fvGioWorld) finish() {
	if w.c != nil && w.freed == 0 {
		w.release()
	}
	if w.r != nil && w.rClosed == 0 {
		w.r.Close()
	}
	if w.f != nil && w.fClosed == 0 {
		w.f.Close()
	}
	if w.d != nil && !w.dClosed {
		// Reading to the end lets the goroutine finish its archive
		// before the pipe closes.
		io.Copy(io.Discard, w.d)
		w.d.Close()
	}
	w.cancel()
	for _, o := range w.watched {
		fvSettle(func() bool { return fvRefs(o.ptr) <= o.want })
		if o.name == "the directory" {
			time.Sleep(fvGoroutineGrace)
		}
		if fvRefs(o.ptr) < o.want {
			// The code released one of the harness's references, and
			// NoOverRelease has said so. Dropping the rest could free
			// it twice, so leak it.
			continue
		}
		obj := gobject.ObjectNewFromInternalPtr(o.ptr)
		for range fvHarnessRefs {
			obj.Unref()
		}
	}
}

func TestFVGiofs(t *testing.T) {
	depth := 6
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "data"), []byte("trayscale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	props := fvNewProps(t, []string{"NoOverRelease", "RefsReleased", "CancelReachesGIO", "ReleaseStopsCancel", "CloseTwiceIsNoop", "ClosedFileRefuses", "OpenWhileLive"})
	fvExplore(t, depth, fvGioOps,
		func() *fvGioWorld {
			ctx, cancel := context.WithCancel(t.Context())
			return &fvGioWorld{props: props, dir: dir, ctx: ctx, cancel: cancel}
		},
		func(w *fvGioWorld, op string, seq []string) { w.step(op, seq) },
		(*fvGioWorld).fingerprint, (*fvGioWorld).finish)
	props.report()
}
