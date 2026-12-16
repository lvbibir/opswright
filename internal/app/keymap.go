package app

import (
	"errors"
	"maps"
	"runtime"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/icons"
	"github.com/lvbibir/opswright/internal/keymap"
	"github.com/lvbibir/opswright/internal/layout"
	"github.com/lvbibir/opswright/locales"
)

// The actions a shortcut runs, by the ID the settings keep their
// shortcut under (settings.Shortcuts).
const (
	actQuickConnect   = "quickConnect"
	actCommandPalette = "commandPalette"
	actNewTab         = "newTab"
	actNextTab        = "nextTab"
	actPrevTab        = "previousTab"
	actClosePane      = "closePane"
	actSplitRight     = "splitRight"
	actSplitDown      = "splitDown"
	actOpenFiles      = "openFiles"
	actFind           = "find"
	actTermSuggest    = "terminalAcceptSuggestion"
	actOpenAI         = "openAI"
	actStopAI         = "stopAI"
	actStopAllAI      = "stopAllAI"
	actSaveFile       = "saveFile"
	actZoomIn         = "zoomIn"
	actZoomOut        = "zoomOut"
	actZoomReset      = "zoomReset"
	actSendBreak      = "sendBreak"
	actBroadcast      = "broadcast"
	actSessionLogs    = "sessionLogs"
	actHistory        = "commandHistory"
	actQuickCommands  = "quickCommands"
	actCompletePath   = "completePath"
	actLock           = "lockApp"
)

// stepTabNumber shows the tab d after the one shown, d before it for a
// negative d, around the ends, as Ctrl+Tab and Ctrl+Shift+Tab step.
func (a *App) stepTabNumber(d int) {
	if n := len(a.ws.Tabs); n > 1 {
		a.showWorkspaceTab((a.ws.Active + d + n) % n)
	}
}

// showWorkspaceTab shows the workspace tab at i, with the keyboard going
// to its focused pane.
func (a *App) showWorkspaceTab(i int) {
	a.ws.Active = i
	a.page = pageWorkspace
	a.focusReq = a.ws.Tabs[i].Focused().ID
}

// Super+Right also sends End in EncodeKey on systems that deliver it.
var suggestionDefaults = [...]keymap.Combo{
	{Key: ui.KeyRight}, {Key: ui.KeyEnd}, {Mods: ui.Super, Key: ui.KeyRight},
}

// action is an action with a shortcut: what it is called, its icon in the
// command palette, and the shortcut it has until one is recorded.
type action struct {
	id    string
	label func(locales.Messages) string
	icon  *icons.Icon
	def   keymap.Combo
	// editor is an action of the editor's window, where Ctrl alone is
	// free, rather than of the main window, where it is the shell's.
	editor bool
}

// actions are the actions with a shortcut, in the order the settings
// list them.
var actions = []action{
	{actCommandPalette, locales.Messages.CommandPalette, icons.Command, keymap.Combo{Mods: aiMods, Key: ui.KeyP}, false},
	{actQuickConnect, locales.Messages.QuickConnect, icons.Quick, keymap.Combo{Mods: appMods, Key: ui.KeyK}, false},
	{actNewTab, locales.Messages.NewTab, icons.Add, keymap.Combo{Mods: appMods, Key: ui.KeyT}, false},
	{actNextTab, locales.Messages.NextTab, icons.Next, keymap.Combo{Mods: ui.Ctrl, Key: ui.KeyTab}, false},
	{actPrevTab, locales.Messages.PreviousTab, icons.Previous, keymap.Combo{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyTab}, false},
	{actClosePane, locales.Messages.ClosePane, icons.Close, keymap.Combo{Mods: appMods, Key: ui.KeyW}, false},
	{actSplitRight, locales.Messages.SplitRight, icons.SplitRight, keymap.Combo{Mods: appMods, Key: ui.KeyD}, false},
	{actSplitDown, locales.Messages.SplitDown, icons.SplitDown, keymap.Combo{Mods: appMods, Key: ui.KeyE}, false},
	{actOpenFiles, locales.Messages.OpenFilesSplit, icons.Folder, keymap.Combo{Mods: appMods, Key: ui.KeyO}, false},
	{actFind, locales.Messages.Find, icons.Search, keymap.Combo{Mods: appMods, Key: ui.KeyF}, false},
	{actTermSuggest, locales.Messages.ShortcutAcceptSuggestion, icons.Completion, suggestionDefaults[0], false},
	{actOpenAI, locales.Messages.OpenAIRight, icons.Robot, keymap.Combo{Mods: aiMods, Key: ui.KeyA}, false},
	{actStopAI, locales.Messages.ShortcutStopAI, icons.Stop, keymap.Combo{Mods: stopMods, Key: ui.KeyPeriod}, false},
	{actStopAllAI, locales.Messages.StopAllAI, icons.Stop, keymap.Combo{Mods: stopAllMods, Key: ui.KeyPeriod}, false},
	{actSaveFile, locales.Messages.ShortcutSaveFile, icons.Save, keymap.Combo{Mods: saveMods, Key: ui.KeyS}, true},
	{actZoomIn, locales.Messages.ZoomIn, icons.ZoomIn, keymap.Combo{Mods: appMods, Key: ui.KeyEqual}, false},
	{actZoomOut, locales.Messages.ZoomOut, icons.ZoomOut, keymap.Combo{Mods: appMods, Key: ui.KeyMinus}, false},
	{actZoomReset, locales.Messages.ZoomReset, icons.Reset, keymap.Combo{Mods: appMods, Key: ui.Key0}, false},
	{actSendBreak, locales.Messages.SendBreak, icons.SendBreak, keymap.Combo{Mods: appMods, Key: ui.KeyB}, false},
	{actBroadcast, locales.Messages.Broadcast, icons.Broadcast, keymap.Combo{Mods: aiMods, Key: ui.KeyM}, false},
	{actSessionLogs, locales.Messages.SessionLogs, icons.FileText, keymap.Combo{Mods: aiMods, Key: ui.KeyL}, false},
	{actHistory, locales.Messages.CommandHistory, icons.History, keymap.Combo{Mods: aiMods, Key: ui.KeyH}, false},
	{actQuickCommands, locales.Messages.QuickCommands, icons.API, keymap.Combo{Mods: ui.Ctrl, Key: ui.KeyM}, false},
	{actCompletePath, locales.Messages.CompletePath, icons.PathList, keymap.Combo{Mods: appMods, Key: ui.KeyJ}, false},
	{actLock, locales.Messages.AppLockAction, icons.Lock, keymap.Combo{Mods: appMods, Key: ui.KeyY}, false},
}

// actionOf is the action with id.
func actionOf(id string) (action, bool) {
	i := slices.IndexFunc(actions, func(ac action) bool { return ac.id == id })
	if i < 0 {
		return action{}, false
	}
	return actions[i], true
}

// shortcutFor returns the effective shortcut of action id with the
// shortcuts recorded in custom, and whether it overrides the default.
// For command suggestions any valid recording replaces the whole default
// set, even when → alone is recorded.
func shortcutFor(custom map[string]string, id string) (keymap.Combo, bool) {
	ac, _ := actionOf(id)
	if s, ok := custom[id]; ok {
		if k, ok := keymap.Parse(s); ok && (k.Unbound() || shortcutRule(ac, k) == ruleOK) {
			return k, id == actTermSuggest || k != ac.def
		}
	}
	return ac.def, false
}

// shortcutOf is the shortcut of action id with the shortcuts recorded in
// custom: its own, unless it has none, one that is cleared or one it may
// not have. A cleared shortcut is unbound and runs on no key.
func shortcutOf(custom map[string]string, id string) keymap.Combo {
	k, _ := shortcutFor(custom, id)
	return k
}

// keyOf is the shortcut of action id.
func (a *App) keyOf(id string) keymap.Combo { return shortcutOf(a.settings.Shortcuts, id) }

// pressed reports whether the shortcut of action id was pressed in c: a
// cleared shortcut, which has no keys, never is.
func (a *App) pressed(c *ui.Context, id string) bool {
	k := a.keyOf(id)
	return k.Key != ui.KeyUnknown && c.Shortcut(k.Mods, k.Key)
}

// bound is menu entry e with the shortcut of action id beside it.
func (a *App) bound(id string, e menuEntry) menuEntry {
	k := a.keyOf(id)
	e.Mods, e.Key = k.Mods, k.Key
	return e
}

// isAppShortcut reports a key the terminal leaves to the app, with the
// shortcuts recorded in custom: the main window's actions. Saving is the
// editor's and accepting a command suggestion is the terminal's, so those
// keys still reach it.
func isAppShortcut(custom map[string]string, k ui.Key, mods ui.Modifiers) bool {
	if k == ui.KeyUnknown {
		return false // a modifier on its own, or Caps Lock: no action runs on it
	}
	for _, ac := range actions {
		if !ac.editor && ac.id != actTermSuggest && shortcutOf(custom, ac.id) == (keymap.Combo{Mods: mods, Key: k}) {
			return true
		}
	}
	return false
}

// rule is whether a shortcut may be an action's, or why not.
type rule int

const (
	ruleOK       rule = iota
	ruleKey           // the key is not one a shortcut may use
	ruleMods          // without the modifiers the window's shortcuts need
	ruleReserved      // the system's, or editing text's
)

// shortcutMods are the modifiers a shortcut of the main window must hold,
// so the keys without them reach the shell, and those of the editor's.
func shortcutMods(editor bool) ui.Modifiers {
	if editor {
		return ui.Ctrl
	}
	return ui.Ctrl | ui.Shift
}

// quickCommandsKey reports the shortcut of the quick commands action that
// may go without the window's modifiers: Ctrl+M, its default, which the
// terminal gives up for the redundant Enter it already sends. Every other
// action keeps the window's modifiers.
func quickCommandsKey(ac action, k keymap.Combo) bool {
	return ac.id == actQuickCommands && k.Mods == ui.Ctrl && k.Key == ui.KeyM
}

// tabStep reports a shortcut of a tab-cycling action that may go without
// the window's modifiers: Ctrl+Tab, as other terminals step through their
// tabs and the terminal leaves it to the app. Ctrl+Shift+Tab, the step
// the other way, holds the modifiers already.
func tabStep(ac action, k keymap.Combo) bool {
	if ac.id != actNextTab && ac.id != actPrevTab {
		return false
	}
	return k.Mods == ui.Ctrl && k.Key == ui.KeyTab
}

// reserved are the shortcuts no action may take: editing text (Select
// All, Copy, Paste, Cut, Undo, Redo) and the terminal's copy and paste;
// for the editor, also closing its tab.
func reserved(editor bool) []keymap.Combo {
	k := func(m ui.Modifiers, key ui.Key) keymap.Combo { return keymap.Combo{Mods: m, Key: key} }
	cs := ui.Ctrl | ui.Shift
	out := []keymap.Combo{k(cs, ui.KeyC), k(cs, ui.KeyV), k(cs, ui.KeyZ), k(cs, ui.KeyI)}
	if editor {
		out = append(out, k(ui.Ctrl, ui.KeyA), k(ui.Ctrl, ui.KeyC), k(ui.Ctrl, ui.KeyV), k(ui.Ctrl, ui.KeyX),
			k(ui.Ctrl, ui.KeyZ), k(ui.Ctrl, ui.KeyY), k(ui.Ctrl, ui.KeyW))
	}
	return out
}

// suggestionOnly keys move text or focus elsewhere; only command
// suggestions may take them.
func suggestionOnly(k ui.Key) bool {
	return k == ui.KeyRight || k == ui.KeyEnd
}

// suggestionRule accepts Tab, →, End and F1–F12 alone, or a key with Ctrl,
// Alt or Super, keeping Ctrl+C and the clipboard shortcuts.
func suggestionRule(k keymap.Combo) rule {
	switch {
	case k.Mods == 0 && (suggestionOnly(k.Key) || k.Key == ui.KeyTab || k.Key >= ui.KeyF1 && k.Key <= ui.KeyF12):
		return ruleOK
	case k.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0:
		return ruleMods
	case k == (keymap.Combo{Mods: ui.Ctrl, Key: ui.KeyC}),
		runtime.GOOS == "windows" && k == (keymap.Combo{Mods: ui.Ctrl, Key: ui.KeyV}),
		slices.Contains(reserved(false), k):
		return ruleReserved
	}
	return ruleOK
}

// shortcutRule says whether k may be the shortcut of ac. Its own default
// always may.
func shortcutRule(ac action, k keymap.Combo) rule {
	if !keymap.Bindable(k.Key) {
		return ruleKey
	}
	if ac.id == actTermSuggest {
		return suggestionRule(k)
	}
	switch {
	case k == ac.def:
		return ruleOK
	case suggestionOnly(k.Key):
		return ruleKey
	case tabStep(ac, k):
		return ruleOK
	case quickCommandsKey(ac, k):
		return ruleOK
	case k.Mods&shortcutMods(ac.editor) != shortcutMods(ac.editor):
		return ruleMods
	case slices.Contains(reserved(ac.editor), k):
		return ruleReserved
	}
	return ruleOK
}

// shortcutProblem is why k cannot be the shortcut of action id, or "".
func (a *App) shortcutProblem(m locales.Messages, id string, k keymap.Combo) string {
	ac, _ := actionOf(id)
	r := shortcutRule(ac, k)
	if id == actTermSuggest && (r == ruleKey || r == ruleMods) {
		return m.ShortcutSuggestionKeys(shortcutText(ui.Super, 0))
	}
	switch r {
	case ruleKey:
		return m.ShortcutKeyInvalid()
	case ruleMods:
		return m.ShortcutNeedsMods(shortcutText(shortcutMods(ac.editor), 0))
	case ruleReserved:
		return m.ShortcutReserved(shortcutText(k.Mods, k.Key))
	}
	for _, other := range actions {
		if other.id != id && a.keyOf(other.id) == k {
			return m.ShortcutTaken(shortcutText(k.Mods, k.Key), other.label(m))
		}
	}
	return ""
}

// setShortcut records k as the shortcut of action id. An action's default
// forgets the one recorded, except for command suggestions, whose
// recording replaces the whole default set.
func (a *App) setShortcut(m locales.Messages, id string, k keymap.Combo) error {
	if p := a.shortcutProblem(m, id, k); p != "" {
		return errors.New(p)
	}
	s := a.settings
	s.Shortcuts = maps.Clone(s.Shortcuts)
	if ac, _ := actionOf(id); k == ac.def && id != actTermSuggest {
		delete(s.Shortcuts, id)
	} else {
		if s.Shortcuts == nil {
			s.Shortcuts = map[string]string{}
		}
		s.Shortcuts[id] = k.String()
	}
	return a.ApplySettings(s)
}

// resetShortcut restores action id's default, refusing when another
// action now holds it.
func (a *App) resetShortcut(m locales.Messages, id string) error {
	ac, _ := actionOf(id)
	if p := a.shortcutProblem(m, id, ac.def); p != "" {
		return errors.New(p)
	}
	s := a.settings
	s.Shortcuts = maps.Clone(s.Shortcuts)
	delete(s.Shortcuts, id)
	return a.ApplySettings(s)
}

// clearShortcut leaves action id unbound until another key is recorded.
func (a *App) clearShortcut(id string) error {
	s := a.settings
	s.Shortcuts = maps.Clone(s.Shortcuts)
	if s.Shortcuts == nil {
		s.Shortcuts = map[string]string{}
	}
	s.Shortcuts[id] = keymap.None
	return a.ApplySettings(s)
}

// shortcuts runs the main window's actions by their shortcuts. None
// takes a key while one is being recorded.
func (a *App) shortcuts(c *ui.Context) {
	if a.recording != "" {
		if a.page == pageSettings && a.prefNow() == prefShortcuts {
			return
		}
		a.recording, a.recordErr = "", ""
	}
	for _, ac := range actions {
		if ac.editor || ac.id == actTermSuggest {
			continue
		}
		if a.pressed(c, ac.id) {
			a.runAction(ac.id)
		}
	}
}

// runAction runs the main window's action id, by its shortcut or from
// the command palette.
func (a *App) runAction(id string) {
	switch id {
	case actLock:
		a.LockApp()
	case actCommandPalette:
		a.openPalette()
	case actQuickConnect:
		a.OpenQuickConnect()
	case actFind:
		if a.page == pageSettings {
			a.prefSearch.focus = true
		} else if cn := a.focused(); a.page == pageWorkspace && cn != nil && cn.kind == layout.Terminal {
			a.finding = true
		}
	case actNewTab:
		if cn := a.focused(); cn != nil {
			a.Connect(cn.host.ID, openAt{})
		} else if id := a.selectedHost(); id != "" {
			a.Connect(id, openAt{})
		}
	case actNextTab:
		a.stepTabNumber(1)
	case actPrevTab:
		a.stepTabNumber(-1)
	case actClosePane:
		if a.page == pageWorkspace {
			a.CloseFocused()
		}
	case actSplitRight:
		a.SplitFocused(layout.Right)
	case actSplitDown:
		a.SplitFocused(layout.Bottom)
	case actOpenFiles:
		a.ToggleFiles()
	case actOpenAI:
		if a.page == pageWorkspace {
			a.ToggleAI()
		}
	case actStopAI:
		a.stopShortcut()
	case actStopAllAI:
		a.StopAllAI()
	case actZoomIn:
		a.stepZoom(1)
	case actZoomOut:
		a.stepZoom(-1)
	case actZoomReset:
		a.stepZoom(0)
	case actSendBreak:
		if cn := a.focused(); a.page == pageWorkspace && cn != nil {
			a.sendBreak(cn)
		}
	case actBroadcast:
		a.ToggleTool(layout.Broadcast)
	case actSessionLogs:
		a.ToggleTool(layout.Logs)
	case actHistory:
		a.ToggleTool(layout.History)
	case actQuickCommands:
		a.openQuickCommands()
	case actCompletePath:
		a.askPathList()
	}
}
