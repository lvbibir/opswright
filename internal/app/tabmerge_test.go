package app

import (
	"slices"
	"testing"

	"github.com/lvbibir/opswright/internal/layout"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// TestMergeAllTabs: merging gathers the terminals of every tab into one
// grid and opens the broadcast pane as its last cell.
func TestMergeAllTabs(t *testing.T) {
	a, _ := newTestApp(t)
	if a.canMergeTabs() {
		t.Fatal("an empty workspace is mergeable")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	if a.canMergeTabs() {
		t.Fatal("one terminal tab is mergeable")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 2})
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 3})
	if !a.canMergeTabs() {
		t.Fatal("three terminal tabs are not mergeable")
	}
	a.MergeAllTabs()
	if len(a.ws.Tabs) != 1 || a.ws.Active != 0 {
		t.Fatalf("%d tabs, active %d", len(a.ws.Tabs), a.ws.Active)
	}
	tab := a.ws.ActiveTab()
	var kinds []layout.Kind
	for _, p := range tab.Panes() {
		kinds = append(kinds, p.Item.Kind)
	}
	want := []layout.Kind{layout.Terminal, layout.Terminal, layout.Terminal, layout.Broadcast}
	if !slices.Equal(kinds, want) {
		t.Fatalf("cells %v", kinds)
	}
	bc := a.toolPane(layout.Broadcast)
	if bc == nil || a.focusReq != bc.id {
		t.Fatalf("broadcast %v, focusReq %d", bc, a.focusReq)
	}
	if tab.Focused().Kind != layout.Terminal {
		t.Errorf("the focus left a terminal: %v", tab.Focused())
	}
	if a.page != pageWorkspace {
		t.Errorf("page %v", a.page)
	}
}

// TestMergeAllTabsLeavesOtherPanes: the panes that are not terminals stay
// in their tabs, and a tab left with none is gone.
func TestMergeAllTabsLeavesOtherPanes(t *testing.T) {
	a, _ := newTestApp(t)
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	a.ws.Open(layout.Item{Kind: layout.Files, ID: 2})
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 3})
	if !a.canMergeTabs() {
		t.Fatal("two terminal tabs are not mergeable")
	}
	a.MergeAllTabs()
	if len(a.ws.Tabs) != 2 {
		t.Fatalf("%d tabs", len(a.ws.Tabs))
	}
	grid := a.ws.ActiveTab()
	bc := a.toolPane(layout.Broadcast)
	if bc == nil {
		t.Fatal("the broadcast pane did not open")
	}
	if got := grid.Items(); !slices.Equal(got, []layout.Item{
		{Kind: layout.Terminal, ID: 1},
		{Kind: layout.Terminal, ID: 3},
		{Kind: layout.Broadcast, ID: bc.id},
	}) {
		t.Fatalf("merged %v", got)
	}
	if got := a.ws.Tabs[1].Items(); !slices.Equal(got, []layout.Item{{Kind: layout.Files, ID: 2}}) {
		t.Errorf("leftover %v", got)
	}
}

// TestSplitCurrentTab: splitting the current tab gives each pane but its
// first a tab of its own.
func TestSplitCurrentTab(t *testing.T) {
	a, _ := newTestApp(t)
	if a.canSplitTab() {
		t.Fatal("no tab to split")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	if a.canSplitTab() {
		t.Fatal("a single pane is called splittable")
	}
	a.ws.SplitFocused(layout.Row, layout.Item{Kind: layout.Terminal, ID: 2})
	if !a.canSplitTab() {
		t.Fatal("a two-pane tab is not splittable")
	}
	a.SplitCurrentTab()
	if len(a.ws.Tabs) != 2 || a.ws.Active != 0 {
		t.Fatalf("%d tabs, active %d", len(a.ws.Tabs), a.ws.Active)
	}
	if a.ws.Tabs[0].Focused().ID != 1 || a.ws.Tabs[1].Focused().ID != 2 {
		t.Errorf("tabs show %d and %d", a.ws.Tabs[0].Focused().ID, a.ws.Tabs[1].Focused().ID)
	}
	if a.canSplitTab() {
		t.Error("a split tab is still splittable")
	}
}

// TestTabCommandsInPalette: the palette finds the two commands only while
// they can do something.
func TestTabCommandsInPalette(t *testing.T) {
	a, _ := newTestApp(t)
	m, tok := locales.In("en"), theme.LightTokens()
	titles := func() []string {
		var out []string
		for _, it := range a.paletteItems(m, tok) {
			out = append(out, it.title)
		}
		return out
	}
	if slices.Contains(titles(), m.MergeAllTabs()) || slices.Contains(titles(), m.SplitTab()) {
		t.Fatal("the tab commands show with nothing to do")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	if slices.Contains(titles(), m.MergeAllTabs()) {
		t.Error("a merge command with one terminal tab")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 2})
	if !slices.Contains(titles(), m.MergeAllTabs()) {
		t.Error("no merge command with two terminal tabs")
	}
	if slices.Contains(titles(), m.SplitTab()) {
		t.Error("a split command with no split tab")
	}
	a.ws.SplitFocused(layout.Row, layout.Item{Kind: layout.Terminal, ID: 3})
	if !slices.Contains(titles(), m.SplitTab()) {
		t.Error("no split command with a split tab")
	}
}
