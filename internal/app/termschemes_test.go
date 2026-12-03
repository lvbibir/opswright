package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/theme"
)

// itermcolors writes sc as iTerm2 does.
func itermcolors(sc theme.Scheme) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>`)
	color := func(key, hex string) {
		v, _ := strconv.ParseUint(hex[1:], 16, 32)
		fmt.Fprintf(&b, `<key>%s</key><dict><key>Blue Component</key><real>%g</real><key>Green Component</key><real>%g</real><key>Red Component</key><real>%g</real></dict>`,
			key, float64(v&0xFF)/255, float64(v>>8&0xFF)/255, float64(v>>16)/255)
	}
	for i, h := range sc.ANSI {
		color(fmt.Sprintf("Ansi %d Color", i), h)
	}
	color("Foreground Color", sc.Foreground)
	color("Background Color", sc.Background)
	b.WriteString(`</dict></plist>`)
	return []byte(b.String())
}

// TestTerminalSchemes: the terminal settings choose a built-in scheme,
// import an .itermcolors file, and delete an imported scheme and a
// built-in one from their context menus, showing the built-in again.
func TestTerminalSchemes(t *testing.T) {
	a, tt := newTestApp(t)
	a.openSettings(prefTerminal)
	tt.SetSize(1200, 2600)
	tt.Frame()
	for _, s := range []string{"Color Scheme", "Follow Appearance", "Dracula", "Solarized Light", "Catppuccin Mocha", "Import a Color Scheme"} {
		if !tt.HasText(s) {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
	}
	tok := theme.DarkTokens()
	if a.termPalette(tok) != tok.Terminal {
		t.Error("no scheme chosen, yet not the app's colors")
	}
	mustClick(t, tt, "Dracula")
	tt.Frame()
	if a.settings.TerminalScheme != "dracula" || a.termPalette(tok).Background != ui.Hex("#282A36") {
		t.Fatalf("dracula not chosen: %q", a.settings.TerminalScheme)
	}

	sumi := theme.Schemes[3]
	sumi.Background = "#1E1B18"
	a.addScheme(en, "/tmp/Sumi Ink.itermcolors", itermcolors(sumi), nil)
	tt.Frame()
	if a.settings.TerminalScheme != theme.CustomPrefix+"Sumi Ink" || a.termPalette(tok).Background != ui.Hex("#1E1B18") {
		t.Fatalf("import not chosen: %q", a.settings.TerminalScheme)
	}
	if !tt.HasText("Sumi Ink") || !tt.HasText("Imported") {
		t.Fatalf("imported scheme not listed: %q", tt.Texts())
	}
	a.addScheme(en, "/tmp/notes.itermcolors", []byte("hello"), nil)
	tt.Frame()
	if !tt.HasText("notes.itermcolors is not an .itermcolors color scheme.") || len(a.settings.TerminalSchemes) != 1 {
		t.Errorf("a bad file: %q", tt.Texts())
	}

	// An imported scheme is deleted from its context menu.
	if err := tt.RightClick("Sumi Ink"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := menuOf(a); !slices.Equal(got, []string{"Edit Colors…", "-", "Delete Color Scheme"}) {
		t.Fatalf("imported scheme menu %q", got)
	}
	if err := chooseMenu(a, tt, "Delete Color Scheme"); err != nil {
		t.Fatal(err)
	}
	if len(a.settings.TerminalSchemes) != 0 || a.settings.TerminalScheme != "" || tt.HasText("Imported") {
		t.Errorf("not deleted: %+v", a.settings.TerminalSchemes)
	}

	// A built-in scheme is deleted the same way, and shown again.
	if err := tt.RightClick("Nord"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := chooseMenu(a, tt, "Delete Color Scheme"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := a.settings.FindTerminalScheme("nord"); ok || !a.settings.HiddenTerminalSchemes() || tt.HasText("Nord") {
		t.Fatalf("nord not deleted: hidden %v, texts %q", a.settings.TerminalSchemesHidden, tt.Texts())
	}
	mustClick(t, tt, "Restore")
	tt.Frame()
	if _, ok := a.settings.FindTerminalScheme("nord"); !ok || a.settings.HiddenTerminalSchemes() || !tt.HasText("Nord") {
		t.Errorf("nord not restored: %+v", a.settings.TerminalSchemesHidden)
	}
}

// TestTerminalSchemeEditor: the editor changes a scheme's colors, keeps
// them, restores the scheme's own (the imported ones for an import) and
// deletes a built-in scheme.
func TestTerminalSchemeEditor(t *testing.T) {
	a, _ := newTestApp(t)
	tok := theme.DarkTokens()
	s := a.settings
	s.TerminalScheme = "dracula"
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if a.termPalette(tok).Background != ui.Hex("#282A36") {
		t.Fatal("dracula is not in force")
	}

	// Editing a built-in keeps its own colors as the base.
	a.openSchemeEditor("dracula")
	f := a.schemeForm
	if f == nil || f.base != theme.Schemes[0] || f.draft != theme.Schemes[0] {
		t.Fatalf("editor draft %+v", f)
	}
	*schemeField(&f.draft, 1) = "#101010" // the background
	a.saveSchemeEdit(en)
	if a.schemeEditing || !a.settings.SchemeEdited("dracula") {
		t.Fatalf("edit not saved: %+v", a.settings.TerminalSchemeEdits)
	}
	if got := a.termPalette(tok).Background; got != ui.Hex("#101010") {
		t.Fatalf("edited colors not in force: %v", got)
	}

	// Restoring goes back to the scheme's own.
	a.restoreScheme(en, "dracula")
	if a.settings.SchemeEdited("dracula") || a.termPalette(tok).Background != ui.Hex("#282A36") {
		t.Error("the edit was not restored")
	}

	// Deleting a built-in hides it, and restoring the built-ins shows it again.
	a.deleteScheme(en, "dracula")
	if _, ok := a.settings.FindTerminalScheme("dracula"); ok || !a.settings.HiddenTerminalSchemes() {
		t.Fatalf("dracula was not deleted: %+v", a.settings.TerminalSchemesHidden)
	}
	s = a.settings
	s.RestoreTerminalSchemes()
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.settings.FindTerminalScheme("dracula"); !ok {
		t.Error("dracula was not restored")
	}

	// An imported scheme's own colors are the ones the file had.
	sumi := theme.Schemes[3]
	sumi.Background = "#1E1B18"
	a.addScheme(en, "/tmp/Sumi Ink.itermcolors", itermcolors(sumi), nil)
	a.openSchemeEditor(theme.CustomPrefix + "Sumi Ink")
	f = a.schemeForm
	if f == nil || f.base.Background != "#1E1B18" {
		t.Fatalf("imported base %+v", f)
	}
	*schemeField(&f.draft, 1) = "#010101"
	a.saveSchemeEdit(en)
	if !a.settings.SchemeEdited(theme.CustomPrefix + "Sumi Ink") {
		t.Fatal("the import's edit was not saved")
	}
	a.restoreScheme(en, theme.CustomPrefix+"Sumi Ink")
	sc, ok := a.settings.FindTerminalScheme(theme.CustomPrefix + "Sumi Ink")
	if !ok || sc.Background != "#1E1B18" {
		t.Fatalf("imported scheme not restored: %+v", sc)
	}
}
