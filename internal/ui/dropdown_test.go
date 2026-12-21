package ui

import (
	"slices"
	"testing"
	"time"

	"codeberg.org/puregotk/puregotk/v4/gtk"
	"deedles.dev/trayscale/internal/gutil"
	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
)

// TestDropDownPopup checks that onDropDownPopup's function runs each
// time the drop down's list pops up.
func TestDropDownPopup(t *testing.T) {
	requireGTK(t)

	w := gtk.NewWindow()
	defer w.Destroy()
	dd := gtk.NewDropDownFromStrings([]string{"a", "b"})
	w.SetChild(&dd.Widget)
	var popups int
	onDropDownPopup(dd, func() { popups++ })
	w.Present()
	iterateFor(300 * time.Millisecond)
	if popups != 0 {
		t.Fatalf("%v popups seen before any popped up", popups)
	}

	for want := 1; want <= 2; want++ {
		dd.Activate() // Pops the list up, as a click does.
		iterateUntil(t, func() bool { return popups >= want })
		popdown(dd)
		iterateFor(300 * time.Millisecond)
		if popups != want {
			t.Fatalf("%v popups seen, not %v", popups, want)
		}
	}
}

func popdown(dd *gtk.DropDown) {
	for child := range gutil.WidgetChildren(&dd.Widget) {
		if popover, ok := gutil.Cast[gtk.Popover](child, gtk.PopoverGLibType()); ok {
			popover.Popdown()
		}
	}
}

// TestWindowActive checks that onWindowActive's function runs each time
// the window becomes the active one, and not when it stops being it.
func TestWindowActive(t *testing.T) {
	requireGTK(t)

	w := gtk.NewWindow()
	defer w.Destroy()
	other := gtk.NewWindow()
	defer other.Destroy()
	var active int
	onWindowActive(w, func() { active++ })

	for want := 1; want <= 2; want++ {
		w.Present()
		iterateUntil(t, w.IsActive)
		if active != want {
			t.Fatalf("%v activations seen, not %v", active, want)
		}
		other.Present()
		iterateUntil(t, func() bool { return !w.IsActive() })
		if active != want {
			t.Fatalf("%v activations seen after another window became active, not %v", active, want)
		}
	}
}

func TestProfileEntriesDistinctByID(t *testing.T) {
	profiles := []ipn.LoginProfile{
		{ID: "p2", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DomainName: "work.ts.net"}},
		{ID: "p1", Name: "alice@example.com", NetworkProfile: ipn.NetworkProfile{DomainName: "home.ts.net"}},
	}

	entries := profileEntries(profiles, false)
	slices.SortFunc(entries, compareProfileEntry)
	require.Len(t, entries, 2)
	require.Equal(t, ipn.ProfileID("p1"), entries[0].ID)
	require.Equal(t, "alice@example.com (home.ts.net)", entries[0].Label)
	require.Equal(t, ipn.ProfileID("p2"), entries[1].ID)
	require.Equal(t, "alice@example.com (work.ts.net)", entries[1].Label)
	require.NotZero(t, compareProfileEntry(entries[0], entries[1]))

	priv := profileEntries(profiles, true)
	slices.SortFunc(priv, compareProfileEntry)
	require.Len(t, priv, 2)
	require.Equal(t, ipn.ProfileID("p1"), priv[0].ID)
	require.Equal(t, "profile-1@example.com", priv[0].Label)
	require.Equal(t, ipn.ProfileID("p2"), priv[1].ID)
	require.Equal(t, "profile-2@example.com", priv[1].Label)
}
