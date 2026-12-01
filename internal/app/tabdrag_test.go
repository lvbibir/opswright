package app

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/layout"
)

// tabTitles are the tabs' own names in order, "" for the host's.
func tabTitles(a *App) []string {
	var out []string
	for _, tab := range a.ws.Tabs {
		out = append(out, tab.Title)
	}
	return out
}

// TestTabDragReorders: a tab dropped on another's first half goes before
// it, on its second half after it; the shown tab stays shown.
func TestTabDragReorders(t *testing.T) {
	a, tt := newTestApp(t)
	for _, name := range []string{"one", "two", "three"} {
		if _, err := a.open(localID, layout.Terminal, openAt{}, nil); err != nil {
			t.Fatal(err)
		}
		a.RenameTab(a.ws.ActiveTab().ID, name)
	}
	tt.Frame()
	tt.Frame()
	drop := func(from, onto string, after bool) {
		t.Helper()
		r := mustFind(t, tt, onto)
		x := r.X + 2
		if after {
			x = r.X + r.W + 40
		}
		dragSidebarTo(t, tt, from, x, r.Y+r.H/2)
		tt.Release(x, r.Y+r.H/2)
		tt.Frame()
		tt.Frame()
	}

	drop("three", "one", false)
	if got := tabTitles(a); !slices.Equal(got, []string{"three", "one", "two"}) {
		t.Fatalf("before: %q", got)
	}
	if a.ws.ActiveTab().Title != "three" {
		t.Errorf("shown tab %q", a.ws.ActiveTab().Title)
	}
	drop("three", "two", true)
	if got := tabTitles(a); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("after: %q", got)
	}
	if a.ws.ActiveTab().Title != "three" || len(a.ws.Tabs[2].Panes()) != 1 {
		t.Errorf("shown tab %q, panes %d", a.ws.ActiveTab().Title, len(a.ws.Tabs[2].Panes()))
	}
}

// dragPaneTo drags the pane showing the item id by its header, as a user
// does, and lets it go at x, y.
func dragPaneTo(t *testing.T, tt *ui.Tester, a *App, id int, x, y float32) {
	t.Helper()
	h := a.paneBounds[id]
	if h.W == 0 {
		t.Fatalf("pane %d has no bounds", id)
	}
	// On the header's lead, clear of its buttons.
	sx, sy := h.X+60, h.Y+20
	tt.Press(sx, sy)
	for i := 1; i <= 10; i++ {
		f := float32(i) / 10
		tt.Move(sx+(x-sx)*f, sy+(y-sy)*f)
		tt.Frame()
	}
	tt.Release(x, y)
	tt.Frame()
	tt.Frame()
}

// stripPoint is a point of the title bar's strip clear of the tabs and
// their buttons: a pane let go there becomes a tab of its own.
func stripPoint(t *testing.T, tt *ui.Tester) (float32, float32) {
	t.Helper()
	add := mustFind(t, tt, "New Tab")
	set := mustFind(t, tt, "Settings")
	if set.X <= add.X+add.W {
		t.Fatalf("no room on the strip: + at %v, settings at %v", add, set)
	}
	return (add.X + add.W + set.X) / 2, add.Y + add.H/2
}

// TestPaneDragOutToStrip: a pane dragged up by its header on to the
// strip, where no tab stands, leaves its tab for one of its own at the
// end, its session with it; a pane alone in its tab is already a tab of
// its own, and stays.
func TestPaneDragOutToStrip(t *testing.T) {
	a, tt := newTestApp(t)
	for _, name := range []string{"one", "two"} {
		if _, err := a.open(localID, layout.Terminal, openAt{}, nil); err != nil {
			t.Fatal(err)
		}
		a.RenameTab(a.ws.ActiveTab().ID, name)
	}
	a.ws.Active = 0
	a.SplitFocused(layout.Right)
	tt.Frame()
	tt.Frame()
	kept, moved := a.ws.Tabs[0].Panes()[0].Item.ID, a.ws.Tabs[0].Panes()[1].Item.ID

	x, y := stripPoint(t, tt)
	dragPaneTo(t, tt, a, moved, x, y)
	if len(a.ws.Tabs) != 3 || a.ws.Active != 2 {
		t.Fatalf("%d tabs, shown %d", len(a.ws.Tabs), a.ws.Active)
	}
	if tab := a.ws.ActiveTab(); tab.Focused().ID != moved || len(tab.Panes()) != 1 {
		t.Fatalf("the tab it left: focus %d, panes %d", tab.Focused().ID, len(tab.Panes()))
	}
	if p := a.ws.Tabs[0].Panes(); len(p) != 1 || p[0].Item.ID != kept {
		t.Fatalf("the tab it came from: %d panes", len(p))
	}
	if a.conns[moved] == nil {
		t.Error("its session did not come with it")
	}

	// Alone in its tab, it has nowhere to go: the strip takes nothing.
	x, y = stripPoint(t, tt)
	dragPaneTo(t, tt, a, moved, x, y)
	if len(a.ws.Tabs) != 3 || a.ws.ActiveTab().Focused().ID != moved {
		t.Fatalf("a lone pane left its tab: %d tabs, shown %d", len(a.ws.Tabs), a.ws.Active)
	}
}

// TestPaneDropOnTab: a pane dropped by its header on a tab becomes a tab
// of its own just there; a pane alone in its tab is that tab, which moves
// there instead.
func TestPaneDropOnTab(t *testing.T) {
	a, tt := newTestApp(t)
	for _, name := range []string{"one", "two", "three"} {
		if _, err := a.open(localID, layout.Terminal, openAt{}, nil); err != nil {
			t.Fatal(err)
		}
		a.RenameTab(a.ws.ActiveTab().ID, name)
	}
	a.ws.Active = 0
	a.SplitFocused(layout.Right)
	tt.Frame()
	tt.Frame()
	moved := a.ws.Tabs[0].Panes()[1].Item.ID

	// Dropped on the first half of "three": a new tab before it, shown.
	onto := mustFind(t, tt, "three")
	dragPaneTo(t, tt, a, moved, onto.X+2, onto.Y+onto.H/2)
	if len(a.ws.Tabs) != 4 || a.ws.Active != 2 {
		t.Fatalf("%d tabs, shown %d, titles %q", len(a.ws.Tabs), a.ws.Active, tabTitles(a))
	}
	if tab := a.ws.ActiveTab(); len(tab.Panes()) != 1 || tab.Focused().ID != moved {
		t.Fatalf("the new tab: panes %d, focus %d", len(tab.Panes()), tab.Focused().ID)
	}
	if a.ws.Tabs[3].Title != "three" {
		t.Fatalf("the new tab is not just before three: %q", tabTitles(a))
	}

	// Now alone in its tab, dropped on the first half of "one": that tab
	// moves there, and no tab is made.
	onto = mustFind(t, tt, "one")
	dragPaneTo(t, tt, a, moved, onto.X+2, onto.Y+onto.H/2)
	if len(a.ws.Tabs) != 4 || a.ws.Active != 0 {
		t.Fatalf("%d tabs, shown %d after the drop", len(a.ws.Tabs), a.ws.Active)
	}
	if a.ws.Tabs[0].Focused().ID != moved || a.ws.Tabs[1].Title != "one" {
		t.Fatalf("the lone pane did not bring its tab to the front: %q", tabTitles(a))
	}
}
