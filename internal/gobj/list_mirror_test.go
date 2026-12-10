package gobj

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"codeberg.org/puregotk/puregotk/v4/gobject"
	"codeberg.org/puregotk/puregotk/v4/gtk"
)

// mirrorRuns returns how many generated sequences a mirror test runs.
// TRAYSCALE_MIRROR_RUNS raises it for a deeper search; the
// verify-list-mirror skill sets it.
func mirrorRuns(t *testing.T, def int) int {
	t.Helper()
	s := os.Getenv("TRAYSCALE_MIRROR_RUNS")
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		t.Fatalf("TRAYSCALE_MIRROR_RUNS=%q is not a positive integer", s)
	}
	return n
}

// TestListMirror checks List.Set against the GListStore it mirrors, over
// generated sequences of Set calls. After every call, the Go mirror
// that Len and All read must be the store's items in order, both must
// be the values sorted and deduplicated by cmp, an entry whose key
// stays must keep its item, the bound list box must have rebuilt rows
// only for added keys and changed values and show every value, and no
// item may outlive its entry.
func TestListMirror(t *testing.T) {
	requireGTK(t)

	runs := mirrorRuns(t, 40)
	for seed := range uint64(runs) {
		r := rand.New(rand.NewPCG(seed, 0x6d6972726f72))
		var history [][]entry
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("seed %d, after Set calls %v: %s", seed, history, fmt.Sprintf(format, args...))
		}

		base := liveItems()
		l := NewList(byKey)
		lb := gtk.NewListBox()
		built := 0
		BindListBox(lb, l, func(e entry) *gtk.Widget {
			built++
			return &gtk.NewLabel(strconv.Itoa(e.val)).Widget
		})

		prev := map[int]struct {
			ptr uintptr
			val int
		}{}
		for range 30 {
			values := make([]entry, r.IntN(9))
			for i := range values {
				values[i] = entry{key: r.IntN(8), val: r.IntN(3)}
			}
			history = append(history, values)

			built = 0
			l.Set(values)

			want := slices.SortedStableFunc(slices.Values(values), byKey)
			want = slices.CompactFunc(want, func(a, b entry) bool { return a.key == b.key })

			if got := slices.Collect(l.All()); !slices.Equal(got, want) {
				fail("All() = %v, want %v", got, want)
			}
			if l.Len() != len(want) {
				fail("Len() = %d, want %d", l.Len(), len(want))
			}
			if n := int(l.store.GetNItems()); n != len(want) {
				fail("store has %d items, want %d", n, len(want))
			}

			wantBuilt := 0
			next := make(map[int]struct {
				ptr uintptr
				val int
			}, len(want))
			for i, w := range want {
				p := l.store.GetItem(uint32(i))
				v := itemAt[entry](p)
				gobject.ObjectNewFromInternalPtr(p).Unref()
				if v != w {
					fail("store item %d = %v, want %v", i, v, w)
				}
				if e := l.entries[i]; e.ptr != p {
					fail("mirror entry %d points at item %#x, store has %#x", i, e.ptr, p)
				}
				old, kept := prev[w.key]
				switch {
				case !kept:
					wantBuilt++
				case old.ptr != p:
					fail("key %d moved from item %#x to %#x", w.key, old.ptr, p)
				case old.val != w.val:
					wantBuilt++
				}
				next[w.key] = struct {
					ptr uintptr
					val int
				}{p, w.val}

				row := lb.GetRowAtIndex(int32(i))
				if row == nil {
					fail("list box has no row %d", i)
				}
				label := gtk.LabelNewFromInternalPtr(row.GetChild().GoPointer())
				if got := label.GetLabel(); got != strconv.Itoa(w.val) {
					fail("row %d shows %q, want %d", i, got, w.val)
				}
			}
			if lb.GetRowAtIndex(int32(len(want))) != nil {
				fail("list box has more than %d rows", len(want))
			}
			if built != wantBuilt {
				fail("rebuilt %d rows, want %d", built, wantBuilt)
			}
			if live := liveItems() - base; live != len(want) {
				fail("%d items live, want %d", live, len(want))
			}
			prev = next
		}

		lb.Unref()
		l.Unref()
		if live := liveItems() - base; live != 0 {
			t.Fatalf("seed %d: %d items live after dropping the list", seed, live)
		}
	}
}
