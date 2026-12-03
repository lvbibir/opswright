package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/icons"
	"github.com/lvbibir/opswright/internal/settings"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// termPalette is the terminal's colors: the chosen scheme's, or the app's
// own for the appearance.
func (a *App) termPalette(tok theme.Tokens) theme.Terminal {
	if sc, ok := a.settings.FindTerminalScheme(a.settings.TerminalScheme); ok {
		return sc.Terminal(tok.Terminal)
	}
	return tok.Terminal
}

// schemeSection chooses the terminal's color scheme among the app's own
// colors, the built-in schemes and the imported ones, edits their colors,
// deletes them and imports more.
func (a *App) schemeSection(c *ui.Context, m locales.Messages, tok theme.Tokens, s *settings.Settings, changed *bool) {
	a.settingsSection(c, tok, icons.Appearance, m.ColorScheme(), func(g *settingsGroup) {
		grid := ui.Row(c.Key("schemes")).Wrap().Gap(10).Padding(14).FillWidth()
		if grid.FileDragOver() {
			grid.Background(tok.Accent.Alpha(0.08))
		}
		for _, p := range grid.DroppedFiles() {
			data, err := readSchemeFile(p)
			a.addScheme(m, p, data, err)
		}
		grid.Children(func() {
			if a.schemeCard(c, m, tok, "", m.SchemeFollowAppearance(), tok.Terminal, s.TerminalScheme == "") {
				s.TerminalScheme, *changed = "", true
			}
			for _, sc := range s.TerminalSchemeList() {
				if a.schemeCard(c, m, tok, sc.ID, sc.Name, sc.Terminal(tok.Terminal), s.TerminalScheme == sc.ID) {
					s.TerminalScheme, *changed = sc.ID, true
				}
			}
		})
		ui.Text(c, m.SchemeManageNote()).FontSize(theme.Caption).TextColor(tok.TextMuted).
			Padding(10, 14, 4, 14).SingleLine()
		g.divider()
		g.row(m.SchemeImport(), m.SchemeImportNote(), func() {
			if pill(c, m.SchemeImportButton(), false, false, a.p.PickFile == nil) {
				a.pickScheme(m)
			}
		})
		if s.HiddenTerminalSchemes() {
			g.row(m.SchemeRestoreAll(), m.SchemeRestoreAllNote(), func() {
				if pill(c, m.SchemeRestoreAllButton(), false, false, false) {
					s.RestoreTerminalSchemes()
					*changed = true
				}
			})
		}
	})
}

// schemeCard is one scheme to choose: a little terminal in its colors and
// its name; it reports a click. A scheme, not the app's own colors, takes
// a right press for its menu: edit its colors, restore them and delete
// it.
func (a *App) schemeCard(c *ui.Context, m locales.Messages, tok theme.Tokens, id, name string, pal theme.Terminal, on bool) bool {
	b := ui.ButtonBase(c.Key("scheme:" + id)).Label(name).Tooltip(name).Checked(on).Width(148).Padding(4).
		Radius(theme.RadiusCard).Cursor(ui.CursorPointer)
	switch {
	case on:
		b.Border(2, tok.Accent)
	case b.Hovered():
		b.Border(2, tok.Text.Alpha(0.25))
	default:
		b.Border(2, ui.Transparent)
	}
	b.Children(func() {
		ui.Column(c).Gap(6).FillWidth().Children(func() {
			schemePreview(c, tok, pal, a.termFamily())
			ui.Text(c, name).FontSize(theme.Footnote).FontWeight(500).SingleLine().Padding(0, 4)
			if note := a.schemeNote(m, id); note != "" {
				ui.Text(c, note).FontSize(theme.Caption).TextColor(tok.TextMuted).SingleLine().Padding(0, 4)
			}
		})
	})
	if id != "" {
		a.contextMenu(b, func() []menuEntry { return a.schemeEntries(m, id) })
	}
	return b.Clicked()
}

// schemeNote says what makes a scheme not the built-in's own: the user's
// colors or the file it was imported from.
func (a *App) schemeNote(m locales.Messages, id string) string {
	switch {
	case id == "":
		return ""
	case a.settings.SchemeEdited(id):
		return m.SchemeEdited()
	case strings.HasPrefix(id, theme.CustomPrefix):
		return m.SchemeImported()
	}
	return ""
}

// schemeEntries is a scheme's context menu: edit its colors and delete
// it, and restore its own colors while it has the user's.
func (a *App) schemeEntries(m locales.Messages, id string) []menuEntry {
	out := []menuEntry{{Icon: icons.Edit, Label: m.SchemeEdit(), Do: func() { a.openSchemeEditor(id) }}}
	if a.settings.SchemeEdited(id) {
		out = append(out, menuEntry{Icon: icons.Reset, Label: m.SchemeRestoreDefaults(), Do: func() { a.restoreScheme(m, id) }})
	}
	return append(out, menuSep, menuEntry{Icon: icons.Delete, Label: m.SchemeDelete(), Danger: true, Do: func() { a.deleteScheme(m, id) }})
}

// deleteScheme removes a scheme: an imported one is forgotten, a built-in
// one is deleted too and can be shown again from the section.
func (a *App) deleteScheme(m locales.Messages, id string) {
	a.chooseSetting(m, func(s *settings.Settings) { s.DeleteTerminalScheme(id) })
}

// restoreScheme drops the user's colors for a scheme, back to its own.
func (a *App) restoreScheme(m locales.Messages, id string) {
	a.chooseSetting(m, func(s *settings.Settings) { s.RestoreTerminalScheme(id) })
}

// schemePrompt is the shell line the previews of a scheme show.
func schemePrompt(c *ui.Context, pal theme.Terminal, font string) {
	ui.RichText(c, ui.Span{Text: "~ ", Color: pal.ANSI[4], Font: font},
		ui.Span{Text: "$ ls", Color: pal.Foreground, Font: font},
		ui.Span{Text: "▍", Color: pal.Cursor, Font: font}).FontSize(theme.Footnote).SingleLine()
}

// schemePreview is a little terminal in the colors of pal, as the scheme
// cards show it.
func schemePreview(c *ui.Context, tok theme.Tokens, pal theme.Terminal, font string) {
	ui.Column(c).Gap(6).Padding(8, 10).FillWidth().Radius(theme.RadiusControl).Background(pal.Background).
		Border(1, tok.Line).Children(func() {
		schemePrompt(c, pal, font)
		ui.Row(c).Gap(4).Children(func() {
			for i := 1; i <= 6; i++ {
				ui.Box(c).Size(12, 12).Radius(theme.Capsule).Background(pal.ANSI[i])
			}
		})
	})
}

// schemeFields are the colors before the ANSI ones the editor changes, in
// the order it shows them; with the 16 ANSI ones they are every color a
// scheme has.
var schemeFields = []struct {
	name func(locales.Messages) string
	get  func(*theme.Scheme) *string
}{
	{func(m locales.Messages) string { return m.SchemeForeground() }, func(s *theme.Scheme) *string { return &s.Foreground }},
	{func(m locales.Messages) string { return m.SchemeBackground() }, func(s *theme.Scheme) *string { return &s.Background }},
	{func(m locales.Messages) string { return m.SchemeCursor() }, func(s *theme.Scheme) *string { return &s.Cursor }},
	{func(m locales.Messages) string { return m.SchemeCursorText() }, func(s *theme.Scheme) *string { return &s.CursorText }},
	{func(m locales.Messages) string { return m.SchemeSelection() }, func(s *theme.Scheme) *string { return &s.Selection }},
}

// ansiNames name the first eight ANSI colors; the rest are their bright
// variants.
var ansiNames = []func(locales.Messages) string{
	func(m locales.Messages) string { return m.ColorBlack() },
	func(m locales.Messages) string { return m.ColorRed() },
	func(m locales.Messages) string { return m.ColorGreen() },
	func(m locales.Messages) string { return m.ColorYellow() },
	func(m locales.Messages) string { return m.ColorBlue() },
	func(m locales.Messages) string { return m.ColorMagenta() },
	func(m locales.Messages) string { return m.ColorCyan() },
	func(m locales.Messages) string { return m.ColorWhite() },
}

// schemeField is the i-th color the editor changes.
func schemeField(s *theme.Scheme, i int) *string {
	if i < len(schemeFields) {
		return schemeFields[i].get(s)
	}
	return &s.ANSI[i-len(schemeFields)]
}

// schemeFieldName names the i-th color the editor changes.
func schemeFieldName(m locales.Messages, i int) string {
	if i < len(schemeFields) {
		return schemeFields[i].name(m)
	}
	n := i - len(schemeFields)
	if n < len(ansiNames) {
		return ansiNames[n](m)
	}
	return m.ColorBright(ansiNames[n%len(ansiNames)](m))
}

// schemeSwatchColor is the i-th color as the editor shows it: the
// foreground, the background and the foreground faded stand in for the
// cursor, the cursor's text and the selection.
func schemeSwatchColor(pal theme.Terminal, i int) ui.Color {
	switch i {
	case 0:
		return pal.Foreground
	case 1:
		return pal.Background
	case 2:
		return pal.Cursor
	case 3:
		return pal.CursorText
	case 4:
		return pal.Selection
	}
	return pal.ANSI[i-5]
}

// hexColor is c as the settings keep a scheme's colors.
func hexColor(c ui.Color) string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// schemeEditForm is the color scheme editor's draft while a.schemeEditing:
// the scheme as the user is changing it, the colors it has without them,
// and the color the picker edits.
type schemeEditForm struct {
	draft theme.Scheme
	base  theme.Scheme
	sel   int
	err   string
}

// openSchemeEditor opens the editor on the scheme with id, its colors as
// they are now.
func (a *App) openSchemeEditor(id string) {
	sc, ok := a.settings.FindTerminalScheme(id)
	if !ok {
		return
	}
	base, _ := a.settings.TerminalSchemeBase(id)
	a.schemeForm, a.schemeEditing = &schemeEditForm{draft: sc, base: base}, true
}

// saveSchemeEdit keeps the editor's colors and chooses the scheme, or
// says why it cannot.
func (a *App) saveSchemeEdit(m locales.Messages) {
	f := a.schemeForm
	if f == nil {
		return
	}
	s := a.Settings()
	s.EditTerminalScheme(f.draft)
	if err := a.ApplySettings(s); err != nil {
		f.err = m.ErrGeneric(err.Error())
		return
	}
	a.schemeEditing = false
}

// schemeEditorView is the color scheme editor: a sample in the colors, a
// swatch of every one of them, and the picker for the one chosen.
func (a *App) schemeEditorView(c *ui.Context, m locales.Messages) {
	f := a.schemeForm
	if f == nil {
		return
	}
	tok := currentTokens(c)
	pal := f.draft.Terminal(tok.Terminal)
	sheet(stickyModal(c, &a.schemeEditing, func() {
		ui.Column(c).Gap(16).Width(460).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				tile(c, icons.Appearance, theme.Brand, 36)
				ui.Column(c).Gap(2).Shrink(1).Children(func() {
					sheetTitle(c, m.SchemeEditTitle())
					ui.Text(c, f.draft.Name).FontSize(theme.Footnote).TextColor(tok.TextMuted).SingleLine()
				})
			})
			a.schemeSample(c, tok, pal)
			ui.Column(c).Gap(8).FillWidth().Children(func() {
				ui.Text(c, m.SchemeColors()+" · "+schemeFieldName(m, f.sel)).FontSize(theme.Body).FontWeight(500)
				ui.Row(c.Key("scheme:swatches")).Wrap().Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
					for i := range len(schemeFields) + 16 {
						a.schemeSwatch(c, tok, f, m, i, pal)
					}
				})
			})
			if col := schemeSwatchColor(pal, f.sel); ui.ColorPicker(c.Key("scheme:picker"), &col).Changed() {
				*schemeField(&f.draft, f.sel) = hexColor(col)
				f.err = ""
			}
			if f.err != "" {
				ui.Text(c, f.err).FontSize(theme.Footnote).TextColor(tok.Danger)
			}
			ui.Row(c).Gap(8).Children(func() {
				if pill(c, m.SchemeRestoreDefaults(), false, false, f.draft == f.base) {
					f.draft, f.err = f.base, ""
				}
				ui.Spacer(c)
				if pill(c, m.Cancel(), false, false, false) {
					a.schemeEditing = false
				}
				if pill(c, m.Save(), true, false, false) {
					a.saveSchemeEdit(m)
				}
			})
		})
	}), tok)
	if !a.schemeEditing {
		a.schemeForm = nil
	}
}

// schemeSample is the terminal in the colors being edited, with every
// color on show.
func (a *App) schemeSample(c *ui.Context, tok theme.Tokens, pal theme.Terminal) {
	font := a.termFamily()
	ui.Column(c.Key("scheme:sample")).FillWidth().Padding(10, 12).Gap(8).Radius(theme.RadiusControl).
		Background(pal.Background).Border(1, tok.Line).Children(func() {
		schemePrompt(c, pal, font)
		ui.Row(c).Wrap().Gap(4).Children(func() {
			for _, col := range pal.ANSI {
				ui.Box(c).Size(14, 14).Radius(theme.RadiusSmall).Background(col)
			}
		})
	})
}

// schemeSwatch is one color of the draft to choose for the picker.
func (a *App) schemeSwatch(c *ui.Context, tok theme.Tokens, f *schemeEditForm, m locales.Messages, i int, pal theme.Terminal) {
	name, col := schemeFieldName(m, i), schemeSwatchColor(pal, i)
	b := ui.ButtonBase(c.Key("scheme:sw:"+strconv.Itoa(i))).Label(name).Tooltip(name).Size(26, 26).
		Radius(theme.RadiusSmall).Background(col).Cursor(ui.CursorPointer).Checked(i == f.sel)
	switch {
	case i == f.sel:
		b.Border(2, tok.Accent)
	case b.Hovered():
		b.Border(2, tok.Text.Alpha(0.4))
	default:
		b.Border(1, tok.Line)
	}
	if b.Clicked() {
		f.sel = i
	}
}

// readSchemeFile reads a color scheme file, refusing one too large to be.
func readSchemeFile(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > theme.MaxITermColors {
		return nil, theme.ErrNotITermColors
	}
	return os.ReadFile(path)
}

// pickScheme imports a scheme through the system's open dialog, off the
// UI thread.
func (a *App) pickScheme(m locales.Messages) {
	title := m.SchemeChooseFile()
	go func() {
		path, err := a.p.PickFile(title)
		if path == "" && err == nil {
			return
		}
		var data []byte
		if err == nil {
			data, err = readSchemeFile(path)
		}
		a.post(func() { a.addScheme(m, path, data, err) })
	}()
}

// addScheme imports the scheme read from path, named after the file, and
// chooses it; one of the same name is replaced.
func (a *App) addScheme(m locales.Messages, path string, data []byte, err error) {
	base := filepath.Base(path)
	name := strings.TrimSuffix(base, filepath.Ext(base))
	if err != nil && err != theme.ErrNotITermColors {
		a.toastError(m.ErrReadFile(base, err.Error()))
		return
	}
	sc, err := theme.ParseITermColors(name, data)
	if err != nil {
		a.toastError(m.ErrSchemeImport(base))
		return
	}
	s := a.settings
	s.AddTerminalScheme(sc)
	if err := a.ApplySettings(s); err != nil {
		a.toastError(m.ErrGeneric(err.Error()))
	}
}
