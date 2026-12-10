package gutil

// Explores every sequence of signal connections, emissions,
// finalizers, finalization, IdleAdd calls from the main thread and from
// other goroutines, main loop runs, and custom sorters up to the bound
// against the real Connect, ConnectNotify, OnFinalize, dispatch, Hold,
// Release, FreeData, IdleAdd, and NewCustomSorter, on two GSimpleActions
// made fresh for each sequence. The registries are package globals that
// outlive a sequence, so the properties compare them with their size
// when the sequence started. Run by
// .agents/skills/verify-gutil-registries/scripts/check-gutil-registries.

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/glib"
	"codeberg.org/puregotk/puregotk/v4/gtk"
)

type fvRegWorld struct {
	props *fvProps
	a, b  *gio.SimpleAction
	aGone bool

	// What the code should do, as the harness's own record.
	aActivate, bActivate, aNotify []string
	aFinalizers                   int
	queued                        []string
	next                          int

	// What it did.
	ran       []string
	finalized int

	dataBase, objsBase int
	slots              int
}

var fvRegOps = []string{
	"A gets activate handler 1",
	"A gets activate handler 2",
	"B gets an activate handler",
	"A gets an enabled notify handler",
	"A gets a finalizer",
	"A is activated",
	"B is activated",
	"A's enabled flips",
	"A is finalized",
	"IdleAdd queues a function",
	"another goroutine calls IdleAdd",
	"the main loop runs",
	"a custom sorter is made and dropped",
}

func fvRegCounts() (nData, nObjs int) {
	data.Lock()
	nData = len(data.m)
	data.Unlock()
	objs.Lock()
	nObjs = len(objs.m)
	objs.Unlock()
	return
}

func fvRegHasEntry(p uintptr) bool {
	objs.Lock()
	defer objs.Unlock()
	_, ok := objs.m[p]
	return ok
}

func fvRegPump() {
	ctx := glib.MainContextDefault()
	for ctx.Iteration(false) {
	}
}

func (w *fvRegWorld) step(op string, seq []string) {
	p := w.props
	trace := strings.Join(seq, "\n")
	expect := func(name string, want []string) {
		p.check(name, slices.Equal(w.ran, want), "ran %v, want %v\n%v", w.ran, want, trace)
		w.ran = nil
	}
	switch op {
	case "A gets activate handler 1", "A gets activate handler 2":
		if w.aGone {
			return
		}
		id := "A" + op[len(op)-1:]
		if slices.Contains(w.aActivate, id) {
			return
		}
		Connect(w.a, w.a.ConnectActivate, func(gio.SimpleAction, uintptr) { w.ran = append(w.ran, id) })
		w.aActivate = append(w.aActivate, id)
	case "B gets an activate handler":
		if len(w.bActivate) > 0 {
			return
		}
		Connect(w.b, w.b.ConnectActivate, func(gio.SimpleAction, uintptr) { w.ran = append(w.ran, "B") })
		w.bActivate = append(w.bActivate, "B")
	case "A gets an enabled notify handler":
		if w.aGone || len(w.aNotify) > 0 {
			return
		}
		ConnectNotify(w.a, "enabled", func() { w.ran = append(w.ran, "N") })
		w.aNotify = append(w.aNotify, "N")
	case "A gets a finalizer":
		if w.aGone || w.aFinalizers > 0 {
			return
		}
		OnFinalize(w.a, func() { w.finalized++ })
		w.aFinalizers++
	case "A is activated":
		if w.aGone {
			return
		}
		w.a.Activate(nil)
		expect("HandlersRunInOrder", w.aActivate)
	case "B is activated":
		w.b.Activate(nil)
		expect("HandlersRunInOrder", w.bActivate)
	case "A's enabled flips":
		if w.aGone {
			return
		}
		w.a.SetEnabled(!w.a.GetEnabled())
		expect("HandlersRunInOrder", w.aNotify)
	case "A is finalized":
		if w.aGone {
			return
		}
		ptr := w.a.GoPointer()
		w.a.Unref()
		w.aGone = true
		p.check("FinalizersRunOnce", w.finalized == w.aFinalizers,
			"A's finalizers ran %d times, want %d\n%v", w.finalized, w.aFinalizers, trace)
		p.check("FinalizeDropsEntry", !fvRegHasEntry(ptr),
			"objs still has an entry for A after it was finalized\n%v", trace)
	case "IdleAdd queues a function", "another goroutine calls IdleAdd":
		if len(w.queued) >= 2 {
			return
		}
		w.next++
		id := "I" + strconv.Itoa(w.next)
		f := func() { w.ran = append(w.ran, id) }
		if op == "IdleAdd queues a function" {
			IdleAdd(f)
		} else {
			done := make(chan struct{})
			go func() { IdleAdd(f); close(done) }()
			<-done
		}
		w.queued = append(w.queued, id)
	case "the main loop runs":
		fvRegPump()
		expect("IdleRunsOnceInOrder", w.queued)
		w.queued = nil
	case "a custom sorter is made and dropped":
		before, _ := fvRegCounts()
		s := NewCustomSorter(func(a, b uintptr) int { return 0 })
		s.Unref()
		after, _ := fvRegCounts()
		p.check("DataReleased", after == before,
			"a dropped sorter left %d entries in data\n%v", after-before, trace)
	}

	nData, _ := fvRegCounts()
	p.check("DataReleased", nData == w.dataBase+len(w.queued),
		"data has %d entries beyond the start, with %d IdleAdd calls waiting\n%v", nData-w.dataBase, len(w.queued), trace)
}

func (w *fvRegWorld) fingerprint() string {
	return fmt.Sprintf("a=%v gone=%v b=%v n=%v fin=%d q=%d", w.aActivate, w.aGone, w.bActivate, w.aNotify, w.aFinalizers, len(w.queued))
}

func (w *fvRegWorld) finish() {
	fvRegPump()
	if !w.aGone {
		w.a.Unref()
	}
	w.b.Unref()
	_, nObjs := fvRegCounts()
	w.props.check("FinalizeDropsEntry", nObjs == w.objsBase,
		"objs has %d entries beyond the start after both actions were finalized", nObjs-w.objsBase)
	got := FreeCallbackSlots()
	w.props.check("CallbackSlotsBounded", got == w.slots,
		"after a sequence, %d purego callback slots are free, %d fewer than before it", got, w.slots-got)
}

func TestFVRegistries(t *testing.T) {
	depth := 8
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	if !gtk.InitCheck() {
		t.Skip("no display")
	}
	// Use each shared callback and package-level GLib callback once, so
	// that its one purego slot is taken before the slots are counted.
	warm := gio.NewSimpleAction("warm", nil)
	Connect(warm, warm.ConnectActivate, func(gio.SimpleAction, uintptr) {})
	ConnectNotify(warm, "enabled", func() {})
	warm.Unref()
	IdleAdd(func() {})
	fvRegPump()
	NewCustomSorter(func(a, b uintptr) int { return 0 }).Unref()
	slots := FreeCallbackSlots()

	props := fvNewProps(t, []string{"HandlersRunInOrder", "FinalizersRunOnce", "FinalizeDropsEntry", "IdleRunsOnceInOrder", "DataReleased", "CallbackSlotsBounded"})
	fvExplore(t, depth, fvRegOps,
		func() *fvRegWorld {
			w := &fvRegWorld{props: props, a: gio.NewSimpleAction("a", nil), b: gio.NewSimpleAction("b", nil), slots: slots}
			w.dataBase, w.objsBase = fvRegCounts()
			return w
		},
		func(w *fvRegWorld, op string, seq []string) { w.step(op, seq) },
		(*fvRegWorld).fingerprint, (*fvRegWorld).finish)
	props.report()
}
