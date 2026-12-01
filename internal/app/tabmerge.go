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
	existing := a.toolPane(layout.Broadcast) != nil
	item := a.broadcastPaneItem()
	t := a.ws.MergeSessions(item)
	if t == nil {
		if !existing {
			delete(a.conns, item.ID) // opened for nothing
		}
		return
	}
	a.page = pageWorkspace
	a.settleFocus(t)
	a.focusReq = item.ID // the broadcast pane takes the keyboard
	a.saveLayout()
	a.invalidate()
}

// broadcastPaneItem is the broadcast pane's item, opening its connection
// when the pane is not open.
func (a *App) broadcastPaneItem() layout.Item {
	if c := a.toolPane(layout.Broadcast); c != nil {
		return c.item()
	}
	a.nextConn++
	c := &conn{id: a.nextConn, kind: layout.Broadcast}
	a.conns[c.id] = c
	return c.item()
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
