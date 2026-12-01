package app

import (
	"slices"
	"testing"

	"github.com/lvbibir/opswright/internal/layout"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// TestMergeAllTabs: merging gathers every tab into one, laid out in a
// grid, and only offers itself once there is more than one tab.
func TestMergeAllTabs(t *testing.T) {
	a, _ := newTestApp(t)
	if a.canMergeTabs() {
		t.Fatal("an empty workspace is mergeable")
	}
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	if a.canMergeTabs() {
		t.Fatal("a single tab is mergeable")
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
	if got := len(a.ws.Tabs[0].Panes()); got != 3 {
		t.Fatalf("%d panes", got)
	}
	if a.page != pageWorkspace || a.focusReq != a.ws.Tabs[0].Focused().ID {
		t.Errorf("page %v, focusReq %d", a.page, a.focusReq)
	}
}

// TestMergeAllTabsKeepsOneFilesPane: a tab holds one files pane, so two of
// them cannot share a tab and the merge is not offered.
func TestMergeAllTabsKeepsOneFilesPane(t *testing.T) {
	a, _ := newTestApp(t)
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 1})
	a.ws.Open(layout.Item{Kind: layout.Files, ID: 2})
	if !a.canMergeTabs() {
		t.Fatal("one files pane among the tabs blocks merging")
	}
	a.ws.Open(layout.Item{Kind: layout.Files, ID: 3})
	if a.canMergeTabs() {
		t.Fatal("two files panes are called mergeable")
	}
	n := len(a.ws.Tabs)
	a.MergeAllTabs()
	if len(a.ws.Tabs) != n {
		t.Errorf("merged anyway: %d tabs", len(a.ws.Tabs))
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
	a.ws.Open(layout.Item{Kind: layout.Terminal, ID: 2})
	if !slices.Contains(titles(), m.MergeAllTabs()) {
		t.Error("no merge command with two tabs")
	}
	if slices.Contains(titles(), m.SplitTab()) {
		t.Error("a split command with no split tab")
	}
	a.ws.SplitFocused(layout.Row, layout.Item{Kind: layout.Terminal, ID: 3})
	if !slices.Contains(titles(), m.SplitTab()) {
		t.Error("no split command with a split tab")
	}
}
