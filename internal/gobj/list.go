package gobj

import (
	"iter"
	"slices"
	"sync"
	"unsafe"

	"codeberg.org/puregotk/puregotk/v4/gio"
	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gobject/types"
	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
)

// Every List shares one item type. Each item's Go value lives in
// items, keyed by the item's instance pointer, and is deleted when the
// item is finalized, so no item costs a callback slot.
var items = struct {
	once   sync.Once
	gtype  types.GType
	parent *gobject.ObjectClass

	sync.Mutex
	values map[uintptr]any
}{values: map[uintptr]any{}}

func itemType() types.GType {
	items.once.Do(func() {
		var classInit gobject.ClassInitFunc = func(tc *gobject.TypeClass, _ uintptr) {
			items.parent = (*gobject.ObjectClass)(unsafe.Pointer(tc.PeekParent()))
			(*gobject.ObjectClass)(unsafe.Pointer(tc)).OverrideFinalize(func(o *gobject.Object) {
				items.Lock()
				delete(items.values, o.GoPointer())
				items.Unlock()
				items.parent.GetFinalize()(o)
			})
		}
		var instInit gobject.InstanceInitFunc = func(*gobject.TypeInstance, *gobject.TypeClass) {}
		var q gobject.TypeQuery
		gobject.NewTypeQuery(gobject.ObjectGLibType(), &q)
		items.gtype = gobject.TypeRegisterStaticSimple(q.Type, "TrayscaleListItem", q.ClassSize, &classInit, q.InstanceSize, &instInit, 0)
	})
	return items.gtype
}

func newItem(v any) *gobject.Object {
	o := gobject.NewObjectWithProperties(itemType(), 0, nil, nil)
	items.Lock()
	items.values[o.GoPointer()] = v
	items.Unlock()
	return o
}

func setItem(p uintptr, v any) {
	items.Lock()
	items.values[p] = v
	items.Unlock()
}

// Item returns the value carried by an item of a List's model, or of a
// model wrapping it.
func Item[T any](obj gobject.Ptr) T {
	return itemAt[T](obj.GoPointer())
}

func itemAt[T any](p uintptr) T {
	items.Lock()
	defer items.Unlock()
	return items.values[p].(T)
}

type listEntry[T comparable] struct {
	ptr uintptr
	val T
}

// List is a GListModel of Go values, kept sorted by cmp. Values that
// compare equal are the same entry.
//
// The List owns its store; call Unref when done with it.
type List[T comparable] struct {
	store   *gio.ListStore
	cmp     func(T, T) int
	entries []listEntry[T]
}

// NewList returns an empty List ordered by cmp.
func NewList[T comparable](cmp func(T, T) int) *List[T] {
	return &List[T]{store: gio.NewListStore(itemType()), cmp: cmp}
}

// Unref drops the List's reference to its store.
func (l *List[T]) Unref() {
	clear(l.entries)
	l.entries = nil
	l.store.Unref()
}

// Model returns the underlying list model, borrowed from l.
func (l *List[T]) Model() gio.ListModel { return l.store }

// Len returns the number of entries.
func (l *List[T]) Len() int { return len(l.entries) }

// All yields the values in order.
func (l *List[T]) All() iter.Seq[T] {
	return func(yield func(T) bool) {
		for _, e := range l.entries {
			if !yield(e.val) {
				return
			}
		}
	}
}

func (l *List[T]) equalEntries(values []T) bool {
	if len(values) != len(l.entries) {
		return false
	}
	for i, v := range values {
		if l.entries[i].val != v {
			return false
		}
	}
	return true
}

// Set makes values the contents of l. Entries that are unchanged keep
// their items, so only rows for added, removed, or changed values are
// rebuilt.
func (l *List[T]) Set(values []T) {
	if len(values) == 0 {
		if len(l.entries) == 0 {
			return
		}
		n := uint32(len(l.entries))
		clear(l.entries)
		l.entries = l.entries[:0]
		l.store.Splice(0, n, nil, 0)
		return
	}
	// l.entries is already strictly sorted and deduplicated by l.cmp,
	// so an elementwise match means values needs no sort or store edit.
	if l.equalEntries(values) {
		return
	}

	want := slices.SortedStableFunc(slices.Values(values), l.cmp)
	want = slices.CompactFunc(want, func(a, b T) bool { return l.cmp(a, b) == 0 })
	if l.equalEntries(want) {
		return
	}

	var i int
	for _, v := range want {
		matched := false
		rem := 0
		for i+rem < len(l.entries) && l.cmp(l.entries[i+rem].val, v) < 0 {
			rem++
		}
		if rem > 0 {
			l.entries = slices.Delete(l.entries, i, i+rem)
			l.store.Splice(uint32(i), uint32(rem), nil, 0)
		}
		if i < len(l.entries) && l.cmp(l.entries[i].val, v) == 0 {
			matched = true
			if l.entries[i].val != v {
				setItem(l.entries[i].ptr, v)
				l.entries[i].val = v
				l.store.ItemsChanged(uint32(i), 1, 1)
			}
		}
		if !matched {
			o := newItem(v)
			p := o.GoPointer()
			l.entries = slices.Insert(l.entries, i, listEntry[T]{ptr: p, val: v})
			l.store.Insert(uint32(i), o)
			o.Unref()
		}
		i++
	}
	if n := len(l.entries); i < n {
		clear(l.entries[i:])
		l.entries = l.entries[:i]
		l.store.Splice(uint32(i), uint32(n-i), nil, 0)
	}
}

// BindListBox binds lb to l, creating each row with row. row returns a
// new widget that the list box takes over.
func BindListBox[T comparable](lb *gtk.ListBox, l *List[T], row func(T) *gtk.Widget) {
	create := func(item uintptr) uintptr {
		w := row(itemAt[T](item))
		// puregotk's constructors sink the floating reference. Hand
		// ours back as floating, which the list box then sinks.
		w.ForceFloating()
		return w.GoPointer()
	}
	lb.BindModel(l.store, &listBoxCreate, gutil.Hold(create), &gutil.FreeData)
}

var listBoxCreate gtk.ListBoxCreateWidgetFunc = func(item, id uintptr) uintptr {
	return gutil.Held[func(uintptr) uintptr](id)(item)
}
