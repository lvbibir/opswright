package app

import (
	"context"
	"errors"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/lvbibir/opswright/internal/codehl"
	"github.com/lvbibir/opswright/internal/icons"
	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// The Compose projects of the Docker window: what `docker compose ls`
// says of the host, a view of their own beside the containers and the
// images, each project with its containers folded away until it is
// opened, and what can be done to a whole project at once.

// composeTimeout bounds one compose command: `up -d` may build and pull
// images, which takes longer than a command of the panel's own.
const composeTimeout = 5 * time.Minute

// composeErrText is a failure of a compose command in words.
func composeErrText(m locales.Messages, err error) string {
	if errors.Is(err, session.ErrNoDocker) || errors.Is(err, session.ErrDockerDenied) {
		return dockerErrText(m, err)
	}
	return m.DockerComposeFailed(err.Error())
}

// readCompose lists the compose projects of the host r reads when it is
// time. It is a reading of its own: the view shows what the containers'
// labels say while it is not there, and a compose that cannot list the
// projects leaves it at that.
func (a *App) readCompose(c *ui.Context, r session.Runner, now bool) {
	d := a.docker
	if d.composeRunning {
		return
	}
	if wait := dockerEvery - c.Now().Sub(d.composeAt); !now && !d.composeAt.IsZero() && wait > 0 {
		c.After(wait)
		return
	}
	d.composeRunning, d.composeAt = true, c.Now()
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		projects, err := session.DockerComposeList(ctx, r)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.composeRunning, d.composeErr = false, err
			if err == nil {
				d.compose, d.composeRead = projects, true
			}
		})
	}()
}

// composeDo does action to the project name, started from the compose
// files it was started with, then reads the lists again.
func (a *App) composeDo(r session.Runner, action session.ComposeAction, name string, files []string) {
	d := a.docker
	if d.composeBusy != "" {
		return
	}
	d.composeBusy = name
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), composeTimeout)
		err := session.ComposeDo(ctx, r, action, name, files)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.composeBusy, d.at, d.composeAt = "", time.Time{}, time.Time{} // read again at once
			if err != nil {
				a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: composeErrText(m, err), Type: "error"}
				})
			}
		})
	}()
}

// composeConfig reads the configuration files of the project p into a
// sheet of their own.
func (a *App) composeConfig(r session.Runner, p session.ComposeProject) {
	d := a.docker
	d.cfgOpen, d.cfgName, d.cfgFiles, d.cfgBusy = true, p.Name, nil, true
	gen, name, paths := d.gen, p.Name, p.ConfigFiles
	go func() {
		files := make([]session.ComposeFile, 0, len(paths))
		for _, path := range paths {
			ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
			text, truncated, err := session.ComposeFileContent(ctx, r, path)
			cancel()
			f := session.ComposeFile{Path: path, Text: text, Truncated: truncated}
			if err != nil {
				f.Err = err.Error()
			}
			files = append(files, f)
		}
		a.post(func() {
			if d.gen != gen || d.cfgName != name {
				return
			}
			d.cfgBusy, d.cfgFiles = false, files
		})
	}()
}

// composeEntries are the menu of the project p: its configuration, and
// what can be done to all of its containers at once.
func (a *App) composeEntries(m locales.Messages, r session.Runner, p session.ComposeProject) []menuEntry {
	d := a.docker
	busy := d.composeBusy != "" || d.busy != ""
	do := func(action session.ComposeAction) func() {
		return func() { a.composeDo(r, action, p.Name, p.ConfigFiles) }
	}
	return []menuEntry{
		{Icon: icons.FileCode, Label: m.DockerComposeViewConfig(), Do: func() { a.composeConfig(r, p) }},
		menuSep,
		{Icon: icons.Resume, Label: m.DockerStart(), Disabled: busy, Do: do(session.ComposeUp)},
		{Icon: icons.Halt, Label: m.DockerStop(), Disabled: busy, Do: do(session.ComposeStop)},
		{Icon: icons.Reconnect, Label: m.DockerRestart(), Disabled: busy, Do: do(session.ComposeRestart)},
		menuSep,
		{Icon: icons.Disconnect, Label: m.DockerComposeDown(), Danger: true, Disabled: busy, Do: func() {
			d.confirm, d.confirmDown, d.confirmDownFiles = true, p.Name, p.ConfigFiles
		}},
	}
}

// composeView is the Compose projects of the host r reads, a table of
// four columns: the project's name, how it runs, what its containers
// use and the compose files it was started with. A project opens into
// the containers of its own, which say the same things of a container:
// its name, how it runs, what it uses while it runs and the ports it
// publishes. groups is what the panel counted.
func (a *App) composeView(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner, groups []session.ComposeProject) {
	d := a.docker
	if d.composeOpen == nil {
		d.composeOpen = map[string]bool{}
	}
	if len(groups) == 0 {
		switch {
		case !d.composeRead && d.composeErr == nil:
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				panelNote(c, tok, m.Loading())
			})
		case d.composeErr != nil && !errors.Is(d.composeErr, session.ErrComposeListUnsupported):
			panelNote(c, tok, composeErrText(m, d.composeErr))
		default:
			panelNote(c, tok, m.DockerComposeNone())
		}
		return
	}
	ui.Column(c.Key("compose")).FillWidth().Grow(1).Shrink(1).MinHeight(0).Children(func() {
		composeHead(c, m, tok)
		ui.Scroll(c.Key("composelist")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for _, p := range groups {
					a.composeProject(c, m, tok, r, p)
				}
			})
		})
	})
}

// The widths of the compose table's first three columns; the fourth
// takes the room left over. They are kept to what their longest values
// need — a project name, a status pill and a usage reading — so that
// the compose files, the one column that is cut when it is long, get
// what is left of the window.
const (
	composeNameWidth   = 260
	composeStatusWidth = 170
	composeUsageWidth  = 170
)

// composeHead is the row of the columns' titles.
func composeHead(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	ui.Row(c.Key("composehead")).Gap(theme.Space(3)).FillWidth().AlignItems(ui.Center).Padding(4, 8).Children(func() {
		title := func(s string, width float32) {
			ui.Text(c, s).FontSize(theme.Caption).FontWeight(600).TextColor(tok.TextMuted).Width(width).Shrink(0).SingleLine()
		}
		title(m.ColName(), composeNameWidth)
		title(m.DockerComposeRunning(), composeStatusWidth)
		title(m.DockerResources(), composeUsageWidth)
		ui.Text(c, m.DockerComposeConfig()).FontSize(theme.Caption).FontWeight(600).TextColor(tok.TextMuted).
			Grow(1).Shrink(1).MinWidth(0).SingleLine()
	})
}

// composeUsageText is what the containers of the project p use, in
// words: the CPU percentages of its containers together and the memory
// they use, of what they were given when every container that reads has
// a limit of its own — the limits of only some of them add up to
// nothing that is true of the project. A container with no reading
// counts for nothing, and a project none of whose containers reads says
// "".
func composeUsageText(p session.ComposeProject, stats map[string]session.ContainerStats) string {
	var cpu, mem, limit float64
	cpuRead, memRead, unlimited := false, false, false
	for _, ct := range p.Containers {
		st, ok := stats[ct.ID]
		if !ok {
			continue
		}
		if c := session.Percent(st.CPU); c >= 0 {
			cpu, cpuRead = cpu+c, true
		}
		used, _, _ := strings.Cut(st.MemUsage, " / ")
		if b := dockerBytes(used); b >= 0 {
			mem, memRead = mem+b, true
		}
		if st.MemLimit > 0 {
			limit += float64(st.MemLimit)
		} else {
			unlimited = true
		}
	}
	parts := make([]string, 0, 2)
	if cpuRead {
		parts = append(parts, strconv.FormatFloat(math.Round(cpu*10)/10, 'f', -1, 64)+"%")
	}
	if memRead {
		usage := dockerBytesText(mem)
		if !unlimited {
			usage += " / " + dockerBytesText(limit)
		}
		parts = append(parts, usage)
	}
	return strings.Join(parts, " · ")
}

// composeFilesShort is the compose files of a project as one short
// line: the directory they share and their names
// ("/srv/shop · compose.yml, override.yml"), or the paths themselves
// when they are not all in one directory, or have no directory at all.
func composeFilesShort(files []string) string {
	if len(files) == 0 {
		return ""
	}
	dir := path.Dir(files[0])
	if dir == "." {
		return strings.Join(files, ", ")
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if path.Dir(f) != dir {
			return strings.Join(files, ", ")
		}
		names = append(names, path.Base(f))
	}
	return dir + " · " + strings.Join(names, ", ")
}

// composePill is a status pill: a dot and a text in a tint, on a light
// wash of it.
func composePill(c *ui.Context, tint ui.Color, text string) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 8).Radius(theme.Capsule).Background(tint.Alpha(0.12)).Shrink(0).Children(func() {
		dot(c, tint)
		ui.Text(c, text).FontSize(theme.Caption).FontWeight(500).TextColor(tint).SingleLine()
	})
}

// composeProject is the project p: its name, how many of its containers
// run, what they use and the compose files it was started with, with
// its containers under it once it is opened. A click on it folds it away
// or opens it. A right click on it opens the menu of what can be done to
// the whole project; one on one of its containers opens that container's
// own menu, the innermost one taking the click.
func (a *App) composeProject(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner, p session.ComposeProject) {
	d := a.docker
	open := d.composeOpen[p.Name]
	row := ui.Row(c.Key("cp:"+p.Name)).Gap(theme.Space(3)).FillWidth().AlignItems(ui.Center).Padding(6, 8).
		Radius(theme.RadiusSmall).Role(ui.RoleTreeItem)
	if row.Clicked() {
		d.composeOpen[p.Name] = !open
	}
	if row.Hovered() {
		row.Background(tok.Hover)
	}
	row.Expanded(open).Children(func() {
		ui.Row(c).Width(composeNameWidth).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			arrow := icons.GroupClosed
			if open {
				arrow = icons.GroupOpen
			}
			ui.Icon(c, arrow.SVG).Size(14, 14).Shrink(0).TextColor(tok.TextMuted)
			softTile(c, icons.Stack, tok.TintAt(3), 20)
			ui.Text(c, p.Name).FontSize(theme.Body).FontWeight(600).Grow(1).Shrink(1).MinWidth(0).SingleLine()
			if d.composeBusy == p.Name {
				ui.Spinner(c)
			}
		})
		ui.Row(c).Width(composeStatusWidth).Shrink(0).AlignItems(ui.Center).Children(func() {
			composeProjectStatus(c, m, tok, p)
		})
		ui.Row(c).Width(composeUsageWidth).Shrink(0).AlignItems(ui.Center).Children(func() {
			usage := orDash(m, composeUsageText(p, d.stats))
			ui.Text(c, usage).FontSize(theme.Caption).TextColor(tok.TextMuted).Shrink(1).MinWidth(0).SingleLine()
		})
		files := orDash(m, composeFilesShort(p.ConfigFiles))
		ui.Text(c, files).Font(a.termFamily()).FontSize(theme.Footnote).TextColor(tok.TextMuted).
			Grow(1).Shrink(1).MinWidth(0).SingleLine().Tooltip(orDash(m, strings.Join(p.ConfigFiles, ", ")))
	})
	a.contextMenu(row, func() []menuEntry { return a.composeEntries(m, r, p) })
	if !open {
		return
	}
	for _, ct := range p.Containers {
		a.composeContainer(c, m, tok, r, ct)
	}
}

// composeProjectStatus is how the project p runs: a pill saying how
// many of its containers run, of how many it has. All of them running is
// the success tint, some of them the warning one, none the muted text.
func composeProjectStatus(c *ui.Context, m locales.Messages, tok theme.Tokens, p session.ComposeProject) {
	running, total := p.Running(), len(p.Containers)
	if total == 0 {
		composePill(c, tok.TextMuted, m.MetricsDash())
		return
	}
	r, t := strconv.Itoa(running), strconv.Itoa(total)
	switch running {
	case 0:
		composePill(c, tok.TextMuted, m.DockerComposeNoneRunning(r, t))
	case total:
		composePill(c, tok.Success, m.DockerComposeAllRunning(r, t))
	default:
		composePill(c, tok.Warning, m.DockerComposeSomeRunning(r, t))
	}
}

// composeContainer is a container of the project above it: its service
// and name, how it runs, what it uses while it runs and the ports it
// publishes, as the containers list shows them. A click on it opens its
// details, as a row of the containers list does, and a right click its
// menu. It is keyed by its own ID: the rows of every project share one
// parent, so an index would give the n-th row of each project the same
// element, and one hover them all.
func (a *App) composeContainer(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner, ct session.Container) {
	d := a.docker
	row := ui.Row(c.Key("ctr:"+ct.ID)).Gap(theme.Space(3)).FillWidth().AlignItems(ui.Center).Padding(6, 8).Radius(theme.RadiusSmall).Children(func() {
		ui.Row(c).Width(composeNameWidth).Shrink(0).Gap(6).AlignItems(ui.Center).PaddingStart(theme.Space(6)).Children(func() {
			if svc := ct.ComposeService(); svc != "" {
				ui.Box(c).Padding(1, 6).Radius(theme.Capsule).Background(tok.Fill).Shrink(0).Children(func() {
					ui.Text(c, svc).FontSize(theme.Caption).TextColor(tok.TextMuted).SingleLine()
				})
			}
			ui.Text(c, ct.Name).FontSize(theme.Footnote).FontWeight(500).Grow(1).Shrink(1).MinWidth(0).SingleLine().Tooltip(ct.Name)
		})
		ui.Row(c).Width(composeStatusWidth).Shrink(0).AlignItems(ui.Center).Children(func() {
			composePill(c, stateTint(tok, ct.State), dockerStateText(m, ct.State))
		})
		ui.Row(c).Width(composeUsageWidth).Shrink(0).AlignItems(ui.Center).Children(func() {
			usage := ""
			if st, ok := d.stats[ct.ID]; ok {
				usage = st.CPU + " · " + dockerMem(st.MemUsage, st.MemLimit)
			}
			ui.Text(c, orDash(m, usage)).FontSize(theme.Caption).TextColor(tok.TextMuted).
				Shrink(1).MinWidth(0).SingleLine()
		})
		dockerPortPills(c, m, tok, ct.Ports)
	})
	if row.Hovered() {
		row.Background(tok.Hover)
	}
	if row.Clicked() {
		d.imgOpen = false
		a.openContainer(ct)
	}
	a.contextMenu(row, func() []menuEntry { return a.containerEntries(m, r, ct.ID) })
}

// dockerStateText is a container's state in words.
func dockerStateText(m locales.Messages, state string) string {
	switch state {
	case "running":
		return m.DockerStateRunning()
	case "paused":
		return m.DockerStatePaused()
	case "restarting":
		return m.DockerStateRestarting()
	case "created":
		return m.DockerStateCreated()
	case "exited":
		return m.DockerStateExited()
	case "dead":
		return m.DockerStateDead()
	}
	return orDash(m, state)
}

// composeConfigText is the configuration of a project as one text, for
// the clipboard.
func composeConfigText(files []session.ComposeFile) string {
	var b strings.Builder
	for _, f := range files {
		b.WriteString("# " + f.Path + "\n" + f.Text + "\n")
	}
	return b.String()
}

// composeCode is the text of one configuration file as the spans of its
// code (internal/codehl), which the sheet keeps while it shows: the
// frames do not tokenize the file again, and do it again only when the
// text or the appearance it was made in changes.
type composeCode struct {
	text  string
	dark  bool
	spans []ui.Span
}

// composeSpans is the file i of the configuration sheet as code, in the
// language its path says and the colors of the window's theme. A file not
// made yet has no spans, which Spans never returns.
func composeSpans(c *ui.Context, d *dockerState, i int, f session.ComposeFile) []ui.Span {
	dark := c.Theme().Dark
	if len(d.cfgCode) != len(d.cfgFiles) {
		d.cfgCode = make([]composeCode, len(d.cfgFiles))
	}
	code := &d.cfgCode[i]
	if code.spans == nil || code.text != f.Text || code.dark != dark {
		*code = composeCode{text: f.Text, dark: dark, spans: codehl.Spans(f.Text, f.Path, editor.DefaultTheme(c.Theme()))}
	}
	return code.spans
}

// composeConfigView is the sheet of a project's configuration files, as
// they are on the server.
func (a *App) composeConfigView(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	d := a.docker
	if !d.cfgOpen {
		return
	}
	w, h := c.Size()
	fam := a.termFamily()
	sheet(ui.Modal(c, &d.cfgOpen, func() {
		ui.Column(c).Gap(12).Width(min(760, w-theme.Space(20))).Height(min(700, h-theme.Space(24))).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).FillWidth().Children(func() {
				tile(c, icons.FileCode, theme.Brand, 36)
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					sheetTitle(c, m.DockerComposeConfigOf(d.cfgName))
					ui.Text(c, m.DockerComposeConfigNote()).FontSize(theme.Caption).TextColor(tok.TextMuted).SingleLine()
				})
				if d.cfgBusy {
					ui.Spinner(c)
				}
				if (IconButton{Icon: icons.Close, Label: m.Close()}).Clicked(c, "composecfgclose") {
					d.cfgOpen = false
				}
			})
			ui.Scroll(c.Key("composecfg")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Radius(theme.RadiusControl).Background(tok.Fill).Children(func() {
				ui.Column(c).Gap(12).FillWidth().Padding(10, 12).Children(func() {
					switch {
					case d.cfgBusy:
						panelNote(c, tok, m.Loading())
					case len(d.cfgFiles) == 0:
						panelNote(c, tok, m.DockerComposeNoConfig())
					}
					for i, f := range d.cfgFiles {
						ui.Column(c.Key("cfg:" + strconv.Itoa(i))).Gap(4).FillWidth().Children(func() {
							ui.Text(c, f.Path).Font(fam).FontSize(theme.Caption).FontWeight(600).TextColor(tok.TextMuted).Selectable()
							if f.Err != "" {
								ui.Text(c, m.DockerComposeReadFailed(f.Path, f.Err)).FontSize(theme.Footnote).TextColor(tok.Warning)
								return
							}
							ui.RichText(c, composeSpans(c, d, i, f)...).Font(fam).FontSize(theme.Caption).Selectable()
							if f.Truncated {
								ui.Text(c, m.DockerComposeTruncated()).FontSize(theme.Caption).TextColor(tok.TextMuted)
							}
						})
					}
				})
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				if pill(c, m.Copy(), false, false, d.cfgBusy || len(d.cfgFiles) == 0) {
					c.WriteClipboard(composeConfigText(d.cfgFiles))
					c.AddToast(ui.Toast{Title: m.Copied(), Type: "success"})
				}
				if pill(c, m.Close(), true, false, false) {
					d.cfgOpen = false
				}
			})
		})
	}), tok)
}
