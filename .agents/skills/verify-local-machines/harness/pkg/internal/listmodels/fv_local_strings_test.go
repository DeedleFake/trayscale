package listmodels

import (
	"fmt"
	"slices"
	"testing"

	"codeberg.org/puregotk/puregotk/v4/gtk"
)

// fvSeqs returns every sequence over alphabet of length 0 to n.
func fvSeqs(alphabet []string, n int) [][]string {
	out := [][]string{nil}
	last := [][]string{nil}
	for range n {
		var next [][]string
		for _, s := range last {
			for _, a := range alphabet {
				next = append(next, append(slices.Clone(s), a))
			}
		}
		out = append(out, next...)
		last = next
	}
	return out
}

// fvWantStrings is UpdateStrings's doc comment as code: keep the
// entries of in that s yields, in their order, then append the values of
// s that in lacks, once each, in s's order.
func fvWantStrings(in, s []string) []string {
	var out []string
	for _, v := range in {
		if slices.Contains(s, v) {
			out = append(out, v)
		}
	}
	for _, v := range s {
		if !slices.Contains(in, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// TestFVUpdateStrings runs UpdateStrings on a real GtkStringList for
// every model of up to FVM entries and every wanted sequence of up to
// FVS values over a four-letter alphabet, duplicates included.
func TestFVUpdateStrings(t *testing.T) {
	p := fvNewProps(t, []string{"StringsMatchDoc", "KeptEntriesNotReplaced", "SequenceReadOnce"})
	alphabet := []string{"a", "b", "c", "d"}
	models := fvSeqs(alphabet, 3)
	wants := fvSeqs(alphabet, 4)
	runs := 0
	for _, in := range models {
		for _, s := range wants {
			runs++
			m := gtk.NewStringList(in)
			// Hold a reference to each original item, so no new item
			// can reuse a freed one's address.
			before := make([]uintptr, len(in))
			held := make([]interface{ Unref() }, len(in))
			for i := range in {
				obj := m.GetObject(uint32(i))
				before[i] = obj.GoPointer()
				held[i] = obj
			}

			reads := 0
			UpdateStrings(m, func(yield func(string) bool) {
				reads++
				for _, v := range s {
					if !yield(v) {
						return
					}
				}
			})

			var got []string
			for _, v := range StringsForward(m) {
				got = append(got, v)
			}
			want := fvWantStrings(in, s)
			p.check("StringsMatchDoc", slices.Equal(got, want),
				"UpdateStrings(model %q, s %q) left %q, but its doc comment promises %q", in, s, got, want)

			// Each entry of in that stays must be the same
			// GtkStringObject, in the same relative order, so a
			// dropdown's selection and bindings on it survive.
			var kept []uintptr
			for i, v := range in {
				if slices.Contains(s, v) {
					kept = append(kept, before[i])
				}
			}
			var now []uintptr
			for i := range min(len(kept), int(m.GetNItems())) {
				obj := m.GetObject(uint32(i))
				now = append(now, obj.GoPointer())
				obj.Unref()
			}
			p.check("KeptEntriesNotReplaced", slices.Equal(now, kept),
				"UpdateStrings(model %q, s %q) replaced or moved an entry it kept: the first %d items were %v, want the original objects %v", in, s, len(kept), now, kept)

			p.check("SequenceReadOnce", reads == 1,
				"UpdateStrings(model %q, s %q) read s %d times, but its doc comment says once", in, s, reads)
			for _, obj := range held {
				obj.Unref()
			}
			m.Unref()
		}
	}
	fmt.Printf("explored %d (model, s) pairs: models of up to 3 entries, s of up to 4 values over %q\n", runs, alphabet)
	p.report()
}
