package gobj

// Explores every sequence of making Go-backed widgets with Class.New
// and with GtkBuilder, parenting and unparenting them, dropping the
// caller's reference, running dispose early, and destroying a
// Go-backed window, against the real Widget, register, init, dispose,
// finalize, New, and Lookup. It never keeps an instance alive itself.
// It tells finalization by the instance leaving its class's map, which
// only finalize does: a weak reference, as gutil.OnFinalize uses, is
// notified by GObject's dispose, so it fires early when dispose runs
// before the last reference goes. Run by
// .agents/skills/verify-gobject-lifecycle/scripts/check-gobject-lifecycle.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"codeberg.org/puregotk/puregotk/v4/adw"
	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gtk"
)

type fvRow struct {
	Base
	Label *gtk.Label

	rec *fvClassRec
}

// fvClassRec is what one instance's Dispose saw.
type fvClassRec struct {
	disposes int
	label    string
	// labelPtr is the row's Label, as a GObject weak pointer that
	// GObject sets to 0 when the Label is finalized.
	labelPtr uintptr
}

// fvRecs keeps every fvClassRec reachable while GObject may still clear
// its labelPtr.
var fvRecs []*fvClassRec

func (r *fvRow) Dispose() {
	if r.rec == nil {
		return
	}
	r.rec.disposes++
	if r.rec.disposes > 1 {
		// A second dispose runs after the first one released the
		// children, so reading the Label here would read a freed
		// object and crash before DisposeOnce could report.
		return
	}
	if r.rec.labelPtr == 0 {
		// The Label was finalized before this Dispose, so reading it
		// would read a freed object.
		r.rec.label = "(finalized)"
		return
	}
	r.rec.label = r.Label.GetLabel()
}

var fvRowClass = Widget[fvRow](WidgetSpec{
	Name:   "FvClassRow",
	Parent: adw.BinGLibType,
	Template: `<?xml version="1.0" encoding="UTF-8"?>
<interface>
  <template class="FvClassRow" parent="AdwBin">
    <property name="child">
      <object class="GtkLabel" id="Label">
        <property name="label">unset</property>
      </object>
    </property>
  </template>
</interface>`,
})

type fvWin struct {
	Base
	rec *fvClassRec
}

func (w *fvWin) Dispose() {
	if w.rec != nil {
		w.rec.disposes++
	}
}

var fvWinClass = Widget[fvWin](WidgetSpec{
	Name:     "FvClassWindow",
	Parent:   gtk.WindowGLibType,
	Template: `<interface><template class="FvClassWindow" parent="GtkWindow"/></interface>`,
})

type fvClassInst struct {
	name     string
	ptr      uintptr
	row      *fvRow
	win      *fvWin
	rec      *fvClassRec
	caller   bool // the caller holds its reference
	parented bool // in the box
	shown    bool // a window not yet destroyed, which GTK holds
	disposed bool // the harness ran dispose early
	gone     bool
}

type fvClassWorld struct {
	props    *fvProps
	trace    string // the sequence so far, for finish's counterexample
	box      *gtk.Box
	insts    []*fvClassInst
	liveBase int
}

var fvClassOps = []string{
	"Class.New makes a row",
	"GtkBuilder makes a row",
	"the first row is added to the box",
	"the first row is removed from the box",
	"the caller drops the first row",
	"dispose runs early on the first row",
	"the caller drops the second row",
	"Class.New makes a window",
	"the window is destroyed",
	"the caller drops the window",
}

func (w *fvClassWorld) find(name string) *fvClassInst {
	for _, in := range w.insts {
		if in.name == name && !in.gone {
			return in
		}
	}
	return nil
}

func (w *fvClassWorld) rows() []*fvClassInst {
	var rs []*fvClassInst
	for _, in := range w.insts {
		if in.row != nil {
			rs = append(rs, in)
		}
	}
	return rs
}

func (w *fvClassWorld) watch(in *fvClassInst, p gobject.Ptr) {
	in.ptr = p.GoPointer()
	w.insts = append(w.insts, in)
}

func (w *fvClassWorld) addRow(name string, r *fvRow, trace string) {
	p := w.props
	in := &fvClassInst{name: name, row: r, rec: new(fvClassRec), caller: true}
	r.rec = in.rec
	if r.Label != nil {
		in.rec.labelPtr = r.Label.GoPointer()
		gobject.ObjectNewFromInternalPtr(in.rec.labelPtr).AddWeakPointer(uintptr(unsafe.Pointer(&in.rec.labelPtr)))
		fvRecs = append(fvRecs, in.rec)
	}
	p.check("TemplateBound", r.Label != nil && r.Label.GetLabel() == "unset",
		"a new row's Label is %v\n%v", r.Label, trace)
	p.check("NewOwnsRef", !r.Widget().IsFloating(), "a new row is floating\n%v", trace)
	w.watch(in, r)
}

func (w *fvClassWorld) row(i int) *fvClassInst {
	rs := w.rows()
	if i >= len(rs) || rs[i].gone {
		return nil
	}
	return rs[i]
}

func (w *fvClassWorld) step(op string, seq []string) {
	trace := strings.Join(seq, "\n")
	w.trace = trace
	switch op {
	case "Class.New makes a row", "GtkBuilder makes a row":
		if len(w.rows()) >= 2 {
			return
		}
		name := "row" + strconv.Itoa(len(w.rows()))
		if op == "Class.New makes a row" {
			w.addRow(name, fvRowClass.New(), trace)
			break
		}
		fvRowClass.GType()
		b := gtk.NewBuilderFromString(`<interface><object class="FvClassRow" id="row"/></interface>`, -1)
		obj := b.GetObject("row")
		b.Unref()
		r, ok := Lookup[fvRow](obj)
		w.props.check("LookupFindsLive", ok, "Lookup doesn't find a row GtkBuilder made\n%v", trace)
		if !ok {
			obj.Unref()
			return
		}
		w.addRow(name, r, trace)
	case "the first row is added to the box":
		if in := w.row(0); in != nil && !in.parented && !in.disposed {
			w.box.Append(in.row.Widget())
			in.parented = true
		}
	case "the first row is removed from the box":
		if in := w.row(0); in != nil && in.parented {
			w.box.Remove(in.row.Widget())
			in.parented = false
		}
	case "the caller drops the first row", "the caller drops the second row":
		i := 0
		if strings.Contains(op, "second") {
			i = 1
		}
		if in := w.row(i); in != nil && in.caller {
			in.caller = false
			in.row.Widget().Unref()
		}
	case "dispose runs early on the first row":
		if in := w.row(0); in != nil && in.caller && !in.parented && !in.disposed {
			gobject.ObjectNewFromInternalPtr(in.ptr).RunDispose()
			in.disposed = true
		}
	case "Class.New makes a window":
		if w.find("win") != nil {
			return
		}
		win := fvWinClass.New()
		in := &fvClassInst{name: "win", win: win, rec: new(fvClassRec), caller: true, shown: true}
		win.rec = in.rec
		w.watch(in, win)
	case "the window is destroyed":
		if in := w.find("win"); in != nil && in.shown {
			in.shown = false
			gtk.WindowNewFromInternalPtr(in.ptr).Destroy()
		}
	case "the caller drops the window":
		if in := w.find("win"); in != nil && in.caller {
			in.caller = false
			in.win.Widget().Unref()
		}
	}
	w.checkAll(trace)
}

func (w *fvClassWorld) checkAll(trace string) {
	p := w.props
	live := 0
	for _, in := range w.insts {
		owned := in.caller || in.parented || in.shown
		if in.gone {
			continue
		}
		held := w.held(in)
		p.check("FinalizedWhenUnowned", held == owned,
			"%s finalized=%v while owned=%v\n%v", in.name, !held, owned, trace)
		wantDisposes := 0
		if !owned || in.disposed {
			wantDisposes = 1
		}
		p.check("DisposeOnce", in.rec.disposes == wantDisposes,
			"%s's Dispose ran %d times, want %d\n%v", in.name, in.rec.disposes, wantDisposes, trace)
		if in.row != nil && in.rec.disposes > 0 {
			p.check("ChildrenAliveInDispose", in.rec.label == "unset",
				"%s's Dispose saw its Label as %q\n%v", in.name, in.rec.label, trace)
		}
		if !owned {
			in.gone = true
			continue
		}
		live++
		var got any
		var ok bool
		if in.row != nil {
			got, ok = Lookup[fvRow](gobject.ObjectNewFromInternalPtr(in.ptr))
			ok = ok && got == in.row
		} else {
			got, ok = Lookup[fvWin](gobject.ObjectNewFromInternalPtr(in.ptr))
			ok = ok && got == in.win
		}
		p.check("LookupFindsLive", ok, "Lookup on live %s gives %p, %v\n%v", in.name, got, ok, trace)
	}
	got := fvRowClass.live() + fvWinClass.live() - w.liveBase
	p.check("InstancesFreed", got == live,
		"the classes hold %d instances, %d are alive\n%v", got, live, trace)
	_, isRow := Lookup[fvRow](w.box)
	p.check("LookupFindsLive", !isRow, "Lookup finds a row for a plain box\n%v", trace)
}

// held reports whether in's class still holds it, which it does until
// finalize. It reads only the class's map, never the object.
func (w *fvClassWorld) held(in *fvClassInst) bool {
	if in.row != nil {
		_, ok := fvRowClass.lookup(in.ptr)
		return ok
	}
	_, ok := fvWinClass.lookup(in.ptr)
	return ok
}

func (w *fvClassWorld) fingerprint() string {
	var b strings.Builder
	for _, in := range w.insts {
		fmt.Fprintf(&b, "%s:%v%v%v%v%v ", in.name, in.caller, in.parented, in.shown, in.disposed, in.gone)
	}
	return b.String()
}

func (w *fvClassWorld) finish() {
	for _, in := range w.insts {
		if in.gone {
			continue
		}
		if in.parented {
			w.box.Remove(in.row.Widget())
		}
		if in.shown {
			gtk.WindowNewFromInternalPtr(in.ptr).Destroy()
		}
		if in.caller {
			if !w.held(in) {
				// The code finalized it while the caller still held a
				// reference. Dropping that reference would free it
				// twice and crash before FinalizedWhenUnowned could
				// report, so leak it.
				w.props.check("FinalizedWhenUnowned", false,
					"%s was finalized while the caller still held it, once the box and windows let go of it\n%v", in.name, w.trace)
				continue
			}
			gobject.ObjectNewFromInternalPtr(in.ptr).Unref()
		}
	}
	w.box.Unref()
}

func TestFVClass(t *testing.T) {
	depth := 7
	if v, err := strconv.Atoi(os.Getenv("FV_MAX_DEPTH")); err == nil {
		depth = v
	}
	requireGTK(t)
	props := fvNewProps(t, []string{"TemplateBound", "NewOwnsRef", "LookupFindsLive", "DisposeOnce", "ChildrenAliveInDispose", "FinalizedWhenUnowned", "InstancesFreed"})
	fvExplore(t, depth, fvClassOps,
		func() *fvClassWorld {
			box := gtk.NewBox(gtk.OrientationVerticalValue, 0)
			box.RefSink()
			box.Unref()
			return &fvClassWorld{props: props, box: box, liveBase: fvRowClass.live() + fvWinClass.live()}
		},
		func(w *fvClassWorld, op string, seq []string) { w.step(op, seq) },
		(*fvClassWorld).fingerprint, (*fvClassWorld).finish)
	props.report()
}
