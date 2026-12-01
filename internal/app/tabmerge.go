package app

import "github.com/lvbibir/opswright/internal/layout"

// MergeAllTabs gathers the terminal panes of every tab into one tab, laid
// out in a grid, and opens the broadcast pane as its last cell: a command
// typed there goes to all of the sessions now side by side. The panes of
// other kinds stay in their tabs (see layout.MergeSessions). It is offered
// only while there are terminals in more than one tab (canMergeTabs).
func (a *App) MergeAllTabs() {
	if !a.canMergeTabs() {
		return
	}
	bc := a.toolPane(layout.Broadcast)
	if bc == nil {
		bc = a.newToolPane(layout.Broadcast)
	}
	a.ws.MergeSessions(bc.item()) // the merged tab focuses a terminal, so the broadcast pane keeps none
	a.page = pageWorkspace
	a.focusReq = bc.id // the broadcast pane takes the keyboard
	a.saveLayout()
	a.invalidate()
}

// canMergeTabs reports whether there is a terminal in more than one tab to
// gather into one.
func (a *App) canMergeTabs() bool {
	n := 0
	for _, t := range a.ws.Tabs {
		if t.Count(layout.Terminal) > 0 {
			n++
		}
	}
	return n >= 2
}

// SplitCurrentTab gives each pane of the current tab but its first a tab
// of its own, just after it, in reading order: the reverse of merging.
func (a *App) SplitCurrentTab() {
	t := a.ws.ActiveTab()
	if t == nil || !a.ws.SplitTab(t.ID) {
		return
	}
	a.page = pageWorkspace
	if t := a.ws.ActiveTab(); t != nil {
		a.focusReq = t.Focused().ID
	}
	a.saveLayout()
	a.invalidate()
}

// canSplitTab reports whether the current tab has more than one pane to
// give tabs of their own.
func (a *App) canSplitTab() bool {
	t := a.ws.ActiveTab()
	return t != nil && len(t.Panes()) > 1
}
