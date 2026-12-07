package app

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/icons"
	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// The Docker panel: the containers and the images of the focused
// session's server, read again every dockerEvery while the panel shows,
// and what can be done to them: start, stop, restart, pause, remove,
// read a container's logs, open a shell in it.

// dockerEvery is how often the panel reads the server again.
const dockerEvery = 5 * time.Second

// dockerTimeout bounds one docker command; dockerLogLines is how much of
// a container's output the logs sheet shows.
const (
	dockerTimeout  = 30 * time.Second
	dockerLogLines = 500
)

// dockerState is what the Docker panel read, of which session, and what
// it does.
type dockerState struct {
	conn, connects, gen int
	running             bool
	at                  time.Time
	info                session.DockerInfo
	read                bool
	err                 error
	// stats is what docker stats read of the running containers, by
	// container ID: a reading of its own, which the list does not wait
	// for and which is nil while it fails.
	stats        map[string]session.ContainerStats
	statsRunning bool
	statsAt      time.Time
	// view is the segment shown: 0 the containers, 1 the images.
	view int
	// host is the host the panel reads, kept for opening a shell in a
	// container on it (dockerShell).
	host       string
	ctrSel     int
	imgSel     int
	ctrList    ui.ListState
	imgList    ui.ListState
	busy       string // the ID being acted on, "" for none
	confirm    bool   // the removal is asked about
	confirmRef string
	confirmImg bool
	logsOpen   bool
	logsRef    string
	logsName   string
	logs       string
	logsBusy   bool
	logsErr    string
	// The details sheet of the container detailRef, read again every
	// dockerEvery while it shows. A click on a row opens it, and the
	// row stays chosen only while it shows.
	detailOpen    bool
	detailRef     string
	detail        session.ContainerDetail
	detailRead    bool
	detailRunning bool
	detailAt      time.Time
	detailErr     error
	// The details sheet of the image imgRef, read as it opens.
	imgOpen    bool
	imgRef     string
	img        session.ImageDetail
	imgRead    bool
	imgRunning bool
	imgErr     error
}

// dockerErrText is a failure of the panel in words.
func dockerErrText(m locales.Messages, err error) string {
	switch {
	case errors.Is(err, session.ErrNoDocker):
		return m.DockerMissing()
	case errors.Is(err, session.ErrDockerDenied):
		return m.DockerDenied()
	}
	return m.DockerFailed(err.Error())
}

// readDocker lists src's containers and images when it is time.
func (a *App) readDocker(c *ui.Context, src *conn, r session.Runner, now bool) {
	d := a.docker
	connects := src.s.Status().Connects
	if d.conn != src.id || d.connects != connects {
		d.gen++
		d.conn, d.connects, d.running, d.at = src.id, connects, false, time.Time{}
		d.info, d.read, d.err, d.busy = session.DockerInfo{}, false, nil, ""
		d.stats, d.statsRunning, d.statsAt = nil, false, time.Time{}
		d.ctrSel, d.imgSel = -1, -1
		d.detailOpen, d.detailRunning = false, false
		d.imgOpen, d.imgRunning = false, false
	}
	if d.running {
		return
	}
	if wait := dockerEvery - c.Now().Sub(d.at); !now && !d.at.IsZero() && wait > 0 {
		c.After(wait)
		return
	}
	if !now && errors.Is(d.err, session.ErrNoDocker) {
		return // no use asking again; the refresh button does
	}
	d.running, d.at = true, c.Now()
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		info, err := session.DockerList(ctx, r)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.running, d.err = false, err
			if err == nil {
				d.info, d.read = info, true
			}
		})
	}()
}

// readDockerStats reads the running containers' resource use when it is
// time. It is a reading of its own: the list shows without it, and a
// server whose docker stats fails shows none.
func (a *App) readDockerStats(c *ui.Context, r session.Runner, now bool) {
	d := a.docker
	if d.statsRunning {
		return
	}
	if wait := dockerEvery - c.Now().Sub(d.statsAt); !now && !d.statsAt.IsZero() && wait > 0 {
		c.After(wait)
		return
	}
	d.statsRunning, d.statsAt = true, c.Now()
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		stats := session.DockerStats(ctx, r)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.statsRunning, d.stats = false, stats
		})
	}()
}

// dockerDo does action to ref on the target r reads, then reads the lists
// again.
func (a *App) dockerDo(r session.Runner, action session.DockerAction, ref string) {
	d := a.docker
	if d.busy != "" {
		return
	}
	d.busy = ref
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		err := session.DockerDo(ctx, r, action, ref)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.busy, d.at, d.detailAt = "", time.Time{}, time.Time{} // read again at once
			if err != nil {
				a.toasts = append(a.toasts, func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: dockerErrText(m, err), Type: "error"}
				})
			}
		})
	}()
}

// dockerLogs reads the logs of the container ref into the logs sheet.
func (a *App) dockerLogs(r session.Runner, ref, name string) {
	d := a.docker
	d.logsOpen, d.logsRef, d.logsName, d.logsBusy, d.logsErr = true, ref, name, true, ""
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		out, err := session.DockerLogs(ctx, r, ref, dockerLogLines)
		cancel()
		a.post(func() {
			if d.gen != gen || d.logsRef != ref {
				return
			}
			d.logsBusy, d.logs = false, out
			if err != nil {
				d.logsErr = err.Error()
			}
		})
	}()
}

// dockerShell opens a terminal on the host in a new tab, which runs a
// shell in the container ref once it is connected: bash where the image
// has it, else sh.
func (a *App) dockerShell(hostID, ref string) {
	if !session.DockerRefOK(ref) {
		return
	}
	docker := "docker"
	if a.docker.info.Sudo {
		docker = "sudo docker"
	}
	// The container's shell is typed once.
	a.openTerminal(hostID, func(cn *conn) {
		cn.container = true
		if cn.start != nil {
			cn.start.once = docker + " exec -it " + ref + ` sh -c "command -v bash >/dev/null && exec bash || exec sh"`
		}
	})
}

// dockerPanel is the Docker panel's body.
func (a *App) dockerPanel(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	if a.docker == nil {
		a.docker = &dockerState{ctrSel: -1, imgSel: -1, ctrList: ui.ListState{RoundRows: true}, imgList: ui.ListState{RoundRows: true}}
	}
	d := a.docker
	cn := a.focused()
	src, r := a.toolSource(cn)
	if note := a.usageNote(m, cn, src, r); note != "" {
		panelNote(c, tok, note)
		return
	}
	d.host = src.host.ID
	a.readDocker(c, src, r, false)
	if d.view == 0 {
		a.readDockerStats(c, r, false) // only the containers show them
	}
	ui.Row(c.Key("dockertools")).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
		formSegmented(c.Key("dockerview"), &d.view, false, m.DockerContainers(strconv.Itoa(len(d.info.Containers))), m.DockerImages(strconv.Itoa(len(d.info.Images)))).
			Label(m.DockerManager()).Grow(1)
		if d.running {
			ui.Spinner(c)
		}
		if (IconButton{Icon: icons.Refresh, Label: m.Refresh(), Disabled: d.running}).Clicked(c, "dockerrefresh") {
			d.err = nil
			a.readDocker(c, src, r, true)
			a.readDockerStats(c, r, true)
		}
	})
	switch {
	case d.err != nil:
		ui.Row(c.Key("dockererr")).FillWidth().Padding(8, 10).Gap(8).Radius(theme.RadiusControl).
			Background(tok.Warning.Alpha(0.12)).Border(1, tok.Warning.Alpha(0.3)).Children(func() {
			ui.Icon(c, icons.Warning.SVG).Size(14, 14).Shrink(0).TextColor(tok.Warning)
			ui.Text(c, dockerErrText(m, d.err)).FontSize(theme.Footnote).Shrink(1)
		})
		if !d.read {
			return
		}
	case !d.read:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			panelNote(c, tok, m.MonitorWaiting())
		})
		return
	}
	if d.view == 0 {
		a.containersView(c, m, tok, r)
	} else {
		a.imagesView(c, m, tok, r)
	}
	a.dockerImageView(c, m, tok, r)
	a.dockerDetailView(c, m, tok, r)
	a.dockerConfirm(c, m, r)
	a.dockerLogsView(c, m, tok, r)
}

// stateTint is the color of a container's state.
func stateTint(tok theme.Tokens, state string) ui.Color {
	switch state {
	case "running":
		return tok.Success
	case "paused", "restarting", "created":
		return tok.Warning
	case "dead":
		return tok.Danger
	}
	return tok.TextMuted
}

// dockerMem is the memory a container uses, and the limit it was given
// when it has one: docker stats shows the host's memory as the limit of
// a container that has none, which says nothing of the container.
func dockerMem(usage string, limit int64) string {
	used, total, ok := strings.Cut(usage, " / ")
	if limit <= 0 || !ok {
		return dockerSize(used)
	}
	return dockerSize(used) + " / " + dockerSize(total)
}

// dockerSize is a docker size ("1.944GiB") with at most one decimal.
func dockerSize(s string) string {
	s = strings.TrimSpace(s)
	n := 0
	for n < len(s) && (s[n] == '.' || s[n] >= '0' && s[n] <= '9') {
		n++
	}
	f, err := strconv.ParseFloat(s[:n], 64)
	if err != nil {
		return s
	}
	return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) + s[n:]
}

// dockerPortsShort is docker's ports line as the list shows it: a port
// published on every interface is 443->443/tcp, not the 0.0.0.0:443->443/tcp
// and :::443->443/tcp docker prints for IPv4 and IPv6 alike. The details
// sheet shows docker's own line.
func dockerPortsShort(ports string) string {
	var out []string
	for _, p := range strings.Split(ports, ",") {
		p = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(p), "0.0.0.0:"), ":::")
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

func (a *App) containersView(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner) {
	d := a.docker
	cs := d.info.Containers
	if len(cs) == 0 {
		panelNote(c, tok, m.DockerNoContainers())
		return
	}
	if !d.detailOpen || d.ctrSel >= len(cs) {
		d.ctrSel = -1
	}
	d.ctrList.Selected = &d.ctrSel
	cols := []ui.TableColumn{
		{Title: m.ColName(), MinWidth: 90},
		{Title: m.DockerColImage(), Width: 120},
		{Title: m.DockerColStatus(), Width: 120},
		{Title: m.BarCPU(), Width: 64, Align: ui.End},
		{Title: m.ColMemory(), Width: 120},
		{Title: m.DockerPorts(), Width: 140},
	}
	tbl := ui.Table(c.Key("containers"), &d.ctrList, cols, len(cs), func(row, col int) {
		ct := cs[row]
		muted := tok.TextMuted
		if d.ctrSel == row {
			muted = tok.AccentText
		}
		// What docker stats read of it: nothing while it does not run.
		cpu, mem := m.MetricsDash(), m.MetricsDash()
		if st, ok := d.stats[ct.ID]; ok {
			cpu, mem = st.CPU, dockerMem(st.MemUsage, st.MemLimit)
		}
		ports := orDash(m, dockerPortsShort(ct.Ports))
		cell := ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				dot(c, stateTint(tok, ct.State))
				ui.Text(c, ct.Name).FontSize(theme.Footnote).SingleLine()
			case 1:
				ui.Text(c, ct.Image).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 2:
				ui.Text(c, ct.Status).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 3:
				ui.Spacer(c)
				ui.Text(c, cpu).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 4:
				ui.Text(c, mem).FontSize(theme.Footnote).TextColor(muted).SingleLine().Tooltip(mem)
			case 5:
				ui.Text(c, ports).FontSize(theme.Footnote).TextColor(muted).SingleLine().Tooltip(ct.Ports)
			}
		})
		a.contextMenu(cell, func() []menuEntry { return a.containerEntries(m, r, ct.ID) })
	}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
	if (tbl.Changed() || tbl.Submitted()) && d.ctrSel >= 0 && d.ctrSel < len(cs) {
		a.openContainer(cs[d.ctrSel])
	}
	if d.ctrSel < 0 {
		panelNote(c, tok, m.DockerPickContainer())
	}
}

// containerActions are the buttons doing to the container ct what its
// menu does.
func (a *App) containerActions(c *ui.Context, m locales.Messages, r session.Runner, ct session.Container) {
	d := a.docker
	ui.Row(c.Key("ctracts")).Gap(2).AlignItems(ui.Center).FillWidth().Children(func() {
		busy := d.busy != ""
		if ct.Running() {
			if (IconButton{Icon: icons.Halt, Label: m.DockerStop(), Disabled: busy}).Clicked(c, "stop") {
				a.dockerDo(r, session.DockerStop, ct.ID)
			}
		} else if (IconButton{Icon: icons.Resume, Label: m.DockerStart(), Disabled: busy}).Clicked(c, "start") {
			a.dockerDo(r, session.DockerStart, ct.ID)
		}
		if (IconButton{Icon: icons.Reconnect, Label: m.DockerRestart(), Disabled: busy}).Clicked(c, "restart") {
			a.dockerDo(r, session.DockerRestart, ct.ID)
		}
		if ct.State == "paused" {
			if (IconButton{Icon: icons.Resume, Label: m.DockerUnpause(), Disabled: busy, Active: true}).Clicked(c, "unpause") {
				a.dockerDo(r, session.DockerUnpause, ct.ID)
			}
		} else if (IconButton{Icon: icons.Pause, Label: m.DockerPause(), Disabled: busy || ct.State != "running"}).Clicked(c, "pause") {
			a.dockerDo(r, session.DockerPause, ct.ID)
		}
		if (IconButton{Icon: icons.Logs, Label: m.DockerLogs()}).Clicked(c, "logs") {
			a.dockerLogs(r, ct.ID, ct.Name)
		}
		if (IconButton{Icon: icons.Terminal, Label: m.DockerShell(), Disabled: ct.State != "running"}).Clicked(c, "shell") {
			d.detailOpen = false
			a.dockerShell(a.docker.host, ct.ID)
		}
		ui.Spacer(c)
		if busy {
			ui.Spinner(c)
		}
		if (IconButton{Icon: icons.Delete, Label: m.DockerRemove(), Danger: true, Disabled: busy}).Clicked(c, "rm") {
			d.confirm, d.confirmRef, d.confirmImg = true, ct.ID, false
		}
	})
}

// containerEntries are the menu of the container id: what the buttons
// of its details do. None once it is gone.
func (a *App) containerEntries(m locales.Messages, r session.Runner, id string) []menuEntry {
	d := a.docker
	i := slices.IndexFunc(d.info.Containers, func(ct session.Container) bool { return ct.ID == id })
	if i < 0 {
		return nil
	}
	ct := d.info.Containers[i]
	busy := d.busy != ""
	do := func(action session.DockerAction) func() { return func() { a.dockerDo(r, action, ct.ID) } }
	es := []menuEntry{{Icon: icons.Info, Label: m.DockerDetails(), Do: func() {
		d.imgOpen = false
		a.openContainer(ct)
	}}, menuSep}
	if ct.Running() {
		es = append(es, menuEntry{Icon: icons.Halt, Label: m.DockerStop(), Disabled: busy, Do: do(session.DockerStop)})
	} else {
		es = append(es, menuEntry{Icon: icons.Resume, Label: m.DockerStart(), Disabled: busy, Do: do(session.DockerStart)})
	}
	es = append(es, menuEntry{Icon: icons.Reconnect, Label: m.DockerRestart(), Disabled: busy, Do: do(session.DockerRestart)})
	if ct.State == "paused" {
		es = append(es, menuEntry{Icon: icons.Resume, Label: m.DockerUnpause(), Disabled: busy, Do: do(session.DockerUnpause)})
	} else {
		es = append(es, menuEntry{Icon: icons.Pause, Label: m.DockerPause(), Disabled: busy || ct.State != "running", Do: do(session.DockerPause)})
	}
	return append(es, menuSep,
		menuEntry{Icon: icons.Logs, Label: m.DockerLogs(), Do: func() { a.dockerLogs(r, ct.ID, ct.Name) }},
		menuEntry{Icon: icons.Terminal, Label: m.DockerShell(), Disabled: ct.State != "running", Do: func() {
			d.detailOpen, d.imgOpen = false, false
			a.dockerShell(d.host, ct.ID)
		}},
		menuSep,
		menuEntry{Icon: icons.Delete, Label: m.DockerRemove(), Danger: true, Disabled: busy, Do: func() {
			d.confirm, d.confirmRef, d.confirmImg = true, ct.ID, false
		}},
	)
}

// imageEntries are the menu of the image id. None once it is gone.
func (a *App) imageEntries(m locales.Messages, r session.Runner, id string) []menuEntry {
	d := a.docker
	i := slices.IndexFunc(d.info.Images, func(im session.Image) bool { return im.ID == id })
	if i < 0 {
		return nil
	}
	return []menuEntry{
		{Icon: icons.Info, Label: m.DockerDetails(), Do: func() { a.openImage(r, id) }},
		menuSep,
		{Icon: icons.Delete, Label: m.DockerRemoveImage(), Danger: true, Disabled: d.busy != "", Do: func() {
			d.confirm, d.confirmRef, d.confirmImg = true, id, true
		}},
	}
}

func (a *App) imagesView(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner) {
	d := a.docker
	is := d.info.Images
	if len(is) == 0 {
		panelNote(c, tok, m.DockerNoImages())
		return
	}
	if !d.imgOpen || d.imgSel >= len(is) {
		d.imgSel = -1
	}
	d.imgList.Selected = &d.imgSel
	cols := []ui.TableColumn{{Title: m.DockerColImage(), MinWidth: 120}, {Title: m.ColSize(), Width: 72, Align: ui.End}, {Title: m.DockerColCreated(), Width: 110}}
	tbl := ui.Table(c.Key("images"), &d.imgList, cols, len(is), func(row, col int) {
		im := is[row]
		muted := tok.TextMuted
		if d.imgSel == row {
			muted = tok.AccentText
		}
		cell := ui.Row(c).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				ui.Text(c, im.Ref()).FontSize(theme.Footnote).SingleLine().Tooltip(im.Ref() + " · " + shortID(im.ID))
			case 1:
				ui.Spacer(c)
				ui.Text(c, im.Size).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 2:
				ui.Text(c, im.Created).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			}
		})
		a.contextMenu(cell, func() []menuEntry { return a.imageEntries(m, r, im.ID) })
	}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
	if (tbl.Changed() || tbl.Submitted()) && d.imgSel >= 0 && d.imgSel < len(is) {
		a.openImage(r, is[d.imgSel].ID)
	}
	if d.imgSel < 0 {
		panelNote(c, tok, m.DockerPickImage())
	}
}

// dockerConfirm asks before a container or an image is removed.
func (a *App) dockerConfirm(c *ui.Context, m locales.Messages, r session.Runner) {
	d := a.docker
	if !d.confirm {
		return
	}
	title, msg, action := m.DockerRemove(), m.DockerRemoveConfirm(a.dockerName(d.confirmRef)), session.DockerRemove
	if d.confirmImg {
		title, msg, action = m.DockerRemoveImage(), m.DockerRemoveImageConfirm(a.dockerName(d.confirmRef)), session.DockerRemoveImage
	}
	if ui.AlertDialog(c, &d.confirm, title, msg, m.Cancel(), m.Delete()) == 1 {
		a.dockerDo(r, action, d.confirmRef)
	}
}

// dockerName is how the panel names the container or image id.
func (a *App) dockerName(id string) string {
	for _, ct := range a.docker.info.Containers {
		if ct.ID == id {
			return ct.Name
		}
	}
	for _, im := range a.docker.info.Images {
		if im.ID == id {
			return im.Ref()
		}
	}
	return shortID(id)
}

// shortID is a Docker ID as docker shows it: 12 hex digits, without the
// "sha256:".
func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// dockerLogsView is the sheet of a container's last lines of output.
func (a *App) dockerLogsView(c *ui.Context, m locales.Messages, tok theme.Tokens, r session.Runner) {
	d := a.docker
	if !d.logsOpen {
		return
	}
	sheet(ui.Modal(c, &d.logsOpen, func() {
		ui.Column(c).Gap(12).Width(720).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).FillWidth().Children(func() {
				tile(c, icons.Logs, theme.Brand, 36)
				ui.Column(c).Gap(2).Grow(1).Shrink(1).Children(func() {
					sheetTitle(c, m.DockerLogsOf(d.logsName))
					ui.Text(c, m.DockerLogsNote(strconv.Itoa(dockerLogLines))).FontSize(theme.Caption).TextColor(tok.TextMuted)
				})
				if d.logsBusy {
					ui.Spinner(c)
				}
				if (IconButton{Icon: icons.Refresh, Label: m.Refresh(), Disabled: d.logsBusy}).Clicked(c, "logsrefresh") {
					a.dockerLogs(r, d.logsRef, d.logsName)
				}
			})
			ui.Scroll(c.Key("logs")).Height(420).FillWidth().Radius(theme.RadiusControl).Background(tok.Fill).Children(func() {
				text := d.logs
				switch {
				case d.logsErr != "":
					text = d.logsErr
				case !d.logsBusy && strings.TrimSpace(text) == "":
					text = m.DockerNoLogs()
				}
				t := ui.Text(c, text).FontSize(theme.Caption).Selectable().Padding(10, 12)
				if a.fonts.term != "" {
					t.Font(a.fonts.term)
				}
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				if pill(c, m.Copy(), false, false, d.logsBusy || d.logs == "") {
					c.WriteClipboard(d.logs)
					c.AddToast(ui.Toast{Title: m.Copied(), Type: "success"})
				}
				if pill(c, m.Close(), true, false, false) {
					d.logsOpen = false
				}
			})
		})
	}), tok)
}
