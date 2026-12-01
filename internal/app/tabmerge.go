package app

import "github.com/lvbibir/opswright/internal/layout"

// MergeAllTabs gathers every tab into one, its panes laid out in a grid,
// and shows it: the tabs' contents end up side by side. A tab keeps one
// files pane and one AI pane (see single.go), so this is offered only
// while the tabs can share one (canMergeTabs).
func (a *App) MergeAllTabs() {
	if !a.canMergeTabs() || !a.ws.MergeAll() {
		return
	}
	a.page = pageWorkspace
	if t := a.ws.ActiveTab(); t != nil {
		a.settleFocus(t)
		a.focusReq = t.Focused().ID
	}
	a.saveLayout()
	a.invalidate()
}

// canMergeTabs reports whether every tab can share one: at least two, and
// no two of them holding a files pane, nor two an AI pane, which a tab
// keeps one of each.
func (a *App) canMergeTabs() bool {
	if len(a.ws.Tabs) < 2 {
		return false
	}
	for _, k := range []layout.Kind{layout.Files, layout.AI} {
		n := 0
		for _, t := range a.ws.Tabs {
			if t.Count(k) > 0 {
				n++
			}
		}
		if n > 1 {
			return false
		}
	}
	return true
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
