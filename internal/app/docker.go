package app

import (
	"cmp"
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

// dockerState is what the Docker window read, of which session, and what
// it does.
type dockerState struct {
	// open is the window showing, on the session cn it was opened on.
	open                bool
	cn                  *conn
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
	// view is the segment shown: 0 the containers, 1 the compose
	// projects, 2 the images, 3 the volumes, 4 the networks.
	view int
	// host is the host the window reads, kept for opening a shell in a
	// container on it (dockerShell).
	host       string
	ctrSel     int
	imgSel     int
	ctrList    ui.ListState
	imgList    ui.ListState
	volList    ui.ListState
	netList    ui.ListState
	ctrSort    ui.SortOrder // the column the containers are sorted by, none for docker's own order
	busy       string       // the ID being acted on, "" for none
	confirm    bool         // the removal is asked about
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
	// The compose projects of the same host, `docker compose ls` read of
	// its own and joined with the containers' labels when drawn.
	compose        []session.ComposeProject
	composeRead    bool
	composeRunning bool
	composeAt      time.Time
	composeErr     error
	// composeOpen are the projects whose containers show, none at first;
	// composeBusy is the project being acted on, "" for none.
	composeOpen map[string]bool
	composeBusy string
	// The networks and the volumes of the same host, read of their own
	// (`docker network ls` and `docker volume ls`, with the subnets an
	// inspect adds to the networks): a reading the lists do not wait for.
	res        session.DockerResources
	resRead    bool
	resRunning bool
	resAt      time.Time
	resErr     error
	// The sheet of the configuration files of the project cfgName.
	cfgOpen  bool
	cfgName  string
	cfgFiles []session.ComposeFile
	cfgBusy  bool
	// cfgCode is what the sheet shows of each of those files, as code:
	// made once for the text and the appearance it was made in.
	cfgCode []composeCode
	// The taking down asked about: the project and the compose files it
	// was started with.
	confirmDown      string
	confirmDownFiles []string
}

// dockerErrText is a failure of the window in words.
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
		d.compose, d.composeRead, d.composeRunning, d.composeAt, d.composeErr = nil, false, false, time.Time{}, nil
		d.res, d.resRead, d.resRunning, d.resAt, d.resErr = session.DockerResources{}, false, false, time.Time{}, nil
		d.composeOpen, d.composeBusy = nil, ""
		d.cfgOpen, d.confirmDown, d.confirmDownFiles = false, "", nil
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

// readDockerResources lists the networks and the volumes of the host r
// reads when it is time. It is a reading of its own, like the compose
// projects': the other views show without it, and a server whose
// networks or volumes cannot be listed shows none of them.
func (a *App) readDockerResources(c *ui.Context, r session.Runner, now bool) {
	d := a.docker
	if d.resRunning {
		return
	}
	if wait := dockerEvery - c.Now().Sub(d.resAt); !now && !d.resAt.IsZero() && wait > 0 {
		c.After(wait)
		return
	}
	d.resRunning, d.resAt = true, c.Now()
	gen := d.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
		res, err := session.DockerResourceList(ctx, r)
		cancel()
		a.post(func() {
			if d.gen != gen {
				return
			}
			d.resRunning, d.resErr = false, err
			if err == nil {
				d.res, d.resRead = res, true
			}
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

// dockerState is the Docker window's state, made on first use.
func (a *App) dockerState() *dockerState {
	if a.docker == nil {
		a.docker = &dockerState{ctrSel: -1, imgSel: -1, ctrList: ui.ListState{RoundRows: true}, imgList: ui.ListState{RoundRows: true}, volList: ui.ListState{RoundRows: true}, netList: ui.ListState{RoundRows: true}}
	}
	return a.docker
}

// close shuts the window and the sheets over it.
func (d *dockerState) close() {
	d.open, d.detailOpen, d.imgOpen, d.logsOpen, d.confirm = false, false, false, false, false
	d.cfgOpen, d.confirmDown, d.confirmDownFiles = false, "", nil
}

// ToggleDocker opens the Docker window on the focused session's host, or
// closes it. The window keeps that session while it shows.
func (a *App) ToggleDocker() {
	d := a.dockerState()
	if d.open {
		d.close()
		return
	}
	cn := a.focused()
	if cn == nil {
		return // nothing to read
	}
	if !a.focusedHostCanRun() {
		a.toast(func(m locales.Messages) ui.Toast { return ui.Toast{Title: m.ToolUnsupported(), Type: "error"} })
		return
	}
	d.cn, d.open = cn, true
}

// dockerWindow is the Docker window: the containers and the images of the
// session it was opened on, as a sheet over the workspace. The details,
// the logs and the removal it asks about are sheets of their own, over it.
func (a *App) dockerWindow(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	d := a.dockerState()
	if !d.open {
		return
	}
	if a.conns[d.cn.id] != d.cn {
		d.close() // the session it was opened on is gone
		return
	}
	src, r := a.toolSource(d.cn)
	w, h := c.Size()
	sheet(ui.Modal(c, &d.open, func() {
		ui.Column(c).Gap(12).Width(min(1000, w-theme.Space(20))).Height(min(760, h-theme.Space(24))).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).FillWidth().Children(func() {
				tile(c, icons.Docker, theme.Brand, 36)
				ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					sheetTitle(c, m.DockerManager())
					ui.Text(c, a.liveHost(d.cn.host).Label()).FontSize(theme.Caption).TextColor(tok.TextMuted).SingleLine()
				})
				if (IconButton{Icon: icons.Close, Label: m.Close()}).Clicked(c, "dockerclose") {
					d.close()
				}
			})
			a.dockerPanel(c, m, tok, d.cn, src, r)
		})
	}), tok)
	if !d.open {
		d.close() // closed by a click on the dimmed window around it, or by Escape
		return
	}
	a.dockerImageView(c, m, tok, r)
	a.dockerDetailView(c, m, tok, r)
	a.dockerConfirm(c, m, r)
	a.dockerLogsView(c, m, tok, r)
	a.composeConfigView(c, m, tok)
}

// dockerPanel is what the Docker window shows of the session cn: its
// containers and its images, and what can be done to them.
func (a *App) dockerPanel(c *ui.Context, m locales.Messages, tok theme.Tokens, cn, src *conn, r session.Runner) {
	d := a.docker
	if note := a.usageNote(m, cn, src, r); note != "" {
		panelNote(c, tok, note)
		return
	}
	d.host = src.host.ID
	a.readDocker(c, src, r, false)
	a.readCompose(c, r, false) // its own view shows them, and counts them
	a.readDockerResources(c, r, false)
	if d.view < 2 {
		a.readDockerStats(c, r, false) // the containers and the compose view show them
	}
	groups := session.ComposeGroups(d.compose, d.info.Containers)
	ui.Row(c.Key("dockertools")).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
		formSegmented(c.Key("dockerview"), &d.view, false,
			m.DockerContainers(strconv.Itoa(len(d.info.Containers))),
			m.DockerComposeProjects(strconv.Itoa(len(groups))),
			m.DockerImages(strconv.Itoa(len(d.info.Images))),
			m.DockerTabVolumes(strconv.Itoa(len(d.res.Volumes))),
			m.DockerTabNetworks(strconv.Itoa(len(d.res.Networks)))).
			Label(m.DockerManager()).Grow(1)
		if d.running {
			ui.Spinner(c)
		}
		if (IconButton{Icon: icons.Refresh, Label: m.Refresh(), Disabled: d.running}).Clicked(c, "dockerrefresh") {
			d.err = nil
			a.readDocker(c, src, r, true)
			a.readDockerStats(c, r, true)
			a.readCompose(c, r, true)
			a.readDockerResources(c, r, true)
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
	switch d.view {
	case 0:
		a.containersView(c, m, tok, r)
	case 1:
		a.composeView(c, m, tok, r, groups)
	case 2:
		a.imagesView(c, m, tok, r)
	case 3:
		a.volumesView(c, m, tok)
	default:
		a.networksView(c, m, tok)
	}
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
	f, unit, ok := dockerNumber(s)
	if !ok {
		return strings.TrimSpace(s)
	}
	return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) + unit
}

// dockerUnits are the binary units docker stats prints a size in, from
// bytes up.
var dockerUnits = []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}

// dockerBytesText is a number of bytes as a docker size ("1.2GiB"), with
// at most one decimal: what the readings of several containers add up
// to, which docker prints for none of them.
func dockerBytesText(bytes float64) string {
	i := 0
	for bytes >= 1024 && i < len(dockerUnits)-1 {
		bytes /= 1024
		i++
	}
	return strconv.FormatFloat(math.Round(bytes*10)/10, 'f', -1, 64) + dockerUnits[i]
}

// dockerBytes is a docker size ("1.944GiB") as bytes, -1 for none. It
// reads what docker stats prints, whose units are binary.
func dockerBytes(s string) float64 {
	f, unit, ok := dockerNumber(s)
	if !ok {
		return -1
	}
	i := slices.Index(dockerUnits, unit)
	if i < 0 {
		return -1
	}
	return f * float64(int64(1)<<(10*i))
}

// dockerNumber is the number a docker figure starts with ("1.944GiB")
// and what follows it; ok is false when it starts with none.
func dockerNumber(s string) (float64, string, bool) {
	s = strings.TrimSpace(s)
	n := 0
	for n < len(s) && (s[n] == '.' || s[n] >= '0' && s[n] <= '9') {
		n++
	}
	f, err := strconv.ParseFloat(s[:n], 64)
	return f, s[n:], err == nil
}

// dockerPortPrefixes are the interfaces docker prints a published port
// on, which say nothing of the port itself: 0.0.0.0 and [::] are every
// interface, and older dockers print ::: for the IPv6 one.
var dockerPortPrefixes = []string{"0.0.0.0:", "[::]:", ":::"}

// dockerPortList is docker's ports line as the lists show it: a port
// published on every interface is 443->443/tcp, not the 0.0.0.0:443->443/tcp
// and [::]:443->443/tcp docker prints for IPv4 and IPv6 alike, and each of
// them is said once. The details sheet shows docker's own line.
func dockerPortList(ports string) []string {
	var out []string
	for _, p := range strings.Split(ports, ",") {
		p = strings.TrimSpace(p)
		for _, prefix := range dockerPortPrefixes {
			p = strings.TrimPrefix(p, prefix)
		}
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// dockerPortsShort is dockerPortList as one line, for the width and the
// order of the ports column.
func dockerPortsShort(ports string) string {
	return strings.Join(dockerPortList(ports), ", ")
}

// dockerPortsShown is how many of a container's ports the lists show as
// capsules; the others are counted in one more.
const dockerPortsShown = 2

// dockerPortPills is the ports a container publishes, each in a capsule
// of its own, and a capsule counting those left out when it has more
// than the lists show; the dash for a container that publishes none. The
// containers list and the compose view show the same ports this way.
func dockerPortPills(c *ui.Context, m locales.Messages, tok theme.Tokens, ports string) {
	list := dockerPortList(ports)
	if len(list) == 0 {
		ui.Text(c, m.MetricsDash()).FontSize(theme.Footnote).TextColor(tok.TextMuted).SingleLine()
		return
	}
	pill := func(text string, tint ui.Color) {
		ui.Box(c).Padding(1, 6).Radius(theme.Capsule).Background(tint.Alpha(0.12)).Shrink(0).Children(func() {
			ui.Text(c, text).FontSize(theme.Caption).TextColor(tint).SingleLine()
		})
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).MinWidth(0).Tooltip(ports).Children(func() {
		for _, p := range list[:min(len(list), dockerPortsShown)] {
			pill(p, tok.Accent)
		}
		if n := len(list) - dockerPortsShown; n > 0 {
			pill("+"+strconv.Itoa(n), tok.TextMuted)
		}
	})
}

// ctrRow is a container as the list shows it: what docker ps said of it,
// and what docker stats read of it while it runs.
type ctrRow struct {
	ct              session.Container
	cpu, mem, ports string
}

// cells are what the row shows in the columns, in ctrColIDs' order.
func (r ctrRow) cells() [6]string {
	return [6]string{r.ct.Name, r.ct.Image, r.ct.Status, r.cpu, r.mem, r.ports}
}

// ctrColIDs name the container table's columns, for the sort and for the
// widths the user gives them.
var ctrColIDs = [6]string{"name", "image", "status", "cpu", "mem", "ports"}

// ctrMaxChars is how many English characters the name and the image of a
// container show at most: a longer one ends with an ellipsis, and its
// whole text is in the tooltip of its cell.
const ctrMaxChars = 28

// ctrMaxText is the width of ctrMaxChars English characters at the size of
// the cells: the average width of the lowercase letters times their count.
func ctrMaxText(c *ui.Context) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: "abcdefghijklmnopqrstuvwxyz", Size: theme.Footnote})
	return w / 26 * ctrMaxChars
}

// ctrColumns are the container table's columns, each as wide as its title
// and its longest cell, the name and the image at most ctrMaxChars English
// characters wide. A table wider than the window scrolls sideways. The
// ports column takes the room left over, so the table is never narrower
// than the window. The user can still drag an edge, or double click it to
// fit a column to its cells: the most the name and the image show caps
// only the width this computes, never the one the user gives them, so
// TableColumn.MaxWidth stays unset.
func ctrColumns(c *ui.Context, m locales.Messages, rows []ctrRow, sorted string) []ui.TableColumn {
	th := c.Theme()
	titles := [6]string{m.ColName(), m.DockerColImage(), m.DockerColStatus(), m.BarCPU(), m.ColMemory(), m.DockerPorts()}
	heads := make([]float32, len(titles))
	widths := make([]float32, len(titles))
	for i, t := range titles {
		w, _ := c.MeasureText(0, ui.Span{Text: t, Weight: 600})
		if ctrColIDs[i] == sorted {
			w += th.Space(1) + th.Space(2.5) // its sort arrow
		}
		heads[i], widths[i] = w, w
	}
	for _, row := range rows {
		for i, t := range row.cells() {
			w, _ := c.MeasureText(0, ui.Span{Text: t, Size: theme.Footnote})
			widths[i] = max(widths[i], w)
		}
	}
	// The name and the image show ctrMaxChars characters at most, their
	// titles still whole.
	most := ctrMaxText(c)
	for _, i := range []int{0, 1} {
		widths[i] = min(widths[i], max(heads[i], most))
	}
	widths[0] += 7 + 6 // the state dot and the gap before the name
	// The ports are capsules: the two shown and the one counting the rest
	// take their padding, and a gap between each, on top of their text.
	widths[5] += (dockerPortsShown+1)*th.Space(3) + dockerPortsShown*th.Space(1)
	pad := 2 * th.Space(2.5)
	cols := make([]ui.TableColumn, len(titles))
	for i, t := range titles {
		cols[i] = ui.TableColumn{Title: t, ID: ctrColIDs[i], Width: widths[i] + pad, Sortable: true}
	}
	cols[5].Width, cols[5].MinWidth = 0, widths[5]+pad // the ports column shares the room left
	return cols
}

// sortCtrRows orders the rows by the column whose header was clicked, in
// docker's own order until one is. A row with no value in that column
// stays last whichever way it sorts.
func sortCtrRows(rows []ctrRow, by ui.SortOrder) {
	i := slices.Index(ctrColIDs[:], by.Column)
	if i < 0 {
		return
	}
	slices.SortStableFunc(rows, func(a, b ctrRow) int {
		x, y := a.cells()[i], b.cells()[i]
		switch i {
		case 3: // CPU, by its percentage
			return cmpReading(session.Percent(x), session.Percent(y), by.Descending)
		case 4: // memory, by what the container holds
			xu, _, _ := strings.Cut(x, " / ")
			yu, _, _ := strings.Cut(y, " / ")
			return cmpReading(dockerBytes(xu), dockerBytes(yu), by.Descending)
		}
		n := strings.Compare(strings.ToLower(x), strings.ToLower(y))
		if by.Descending {
			return -n
		}
		return n
	})
}

// cmpReading orders two readings, the ones there are not (-1) last
// whichever way they sort.
func cmpReading(x, y float64, desc bool) int {
	switch {
	case x < 0 && y < 0:
		return 0
	case x < 0:
		return 1
	case y < 0:
		return -1
	}
	n := cmp.Compare(x, y)
	if desc {
		return -n
	}
	return n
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
	rows := make([]ctrRow, len(cs))
	for i, ct := range cs {
		row := ctrRow{ct: ct, cpu: m.MetricsDash(), mem: m.MetricsDash(), ports: orDash(m, dockerPortsShort(ct.Ports))}
		if st, ok := d.stats[ct.ID]; ok {
			row.cpu, row.mem = st.CPU, dockerMem(st.MemUsage, st.MemLimit)
		}
		rows[i] = row
	}
	sortCtrRows(rows, d.ctrSort)
	d.ctrList.Selected = &d.ctrSel
	d.ctrList.Sort = &d.ctrSort
	d.ctrList.Key = func(row int) any { return rows[row].ct.ID }
	cols := ctrColumns(c, m, rows, d.ctrSort.Column)
	tbl := ui.Table(c.Key("containers"), &d.ctrList, cols, len(rows), func(row, col int) {
		ct := rows[row].ct
		muted := tok.TextMuted
		if d.ctrSel == row {
			muted = tok.AccentText
		}
		cell := ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				dot(c, stateTint(tok, ct.State))
				ui.Text(c, ct.Name).FontSize(theme.Footnote).SingleLine().Tooltip(ct.Name)
			case 1:
				ui.Text(c, ct.Image).FontSize(theme.Footnote).TextColor(muted).SingleLine().Tooltip(ct.Image)
			case 2:
				ui.Text(c, ct.Status).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 3:
				ui.Text(c, rows[row].cpu).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 4:
				ui.Text(c, rows[row].mem).FontSize(theme.Footnote).TextColor(muted).SingleLine().Tooltip(rows[row].mem)
			case 5:
				dockerPortPills(c, m, tok, ct.Ports)
			}
		})
		a.contextMenu(cell, func() []menuEntry { return a.containerEntries(m, r, ct.ID) })
	}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
	if (tbl.Changed() || tbl.Submitted()) && d.ctrSel >= 0 && d.ctrSel < len(rows) {
		a.openContainer(rows[d.ctrSel].ct)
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
	// Every column shares the room left over, so that none of them takes
	// it all: each is as wide as its content and its share of what is
	// left, down to a width its longest value still fits in. The image,
	// the longest of them, is the only one that may be cut short, and its
	// whole name is in a tooltip.
	cols := []ui.TableColumn{
		{Title: m.DockerColImage(), MinWidth: 300},
		{Title: m.DockerColID(), MinWidth: 120},
		{Title: m.ColSize(), MinWidth: 90},
		{Title: m.DockerColCreated(), MinWidth: 140},
	}
	tbl := ui.Table(c.Key("images"), &d.imgList, cols, len(is), func(row, col int) {
		im := is[row]
		muted := tok.TextMuted
		if d.imgSel == row {
			muted = tok.AccentText
		}
		cell := ui.Row(c).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				ui.Text(c, im.Ref()).FontSize(theme.Footnote).SingleLine().Tooltip(im.Ref())
			case 1:
				ui.Text(c, shortID(im.ID)).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 2:
				ui.Text(c, im.Size).FontSize(theme.Footnote).TextColor(muted).SingleLine()
			case 3:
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

// dockerResourceWait is what the volumes and the networks views show
// while they have nothing to draw: the failure of the reading, the
// reading itself, or the note that the server has none of them. It
// reports whether the view goes on to its table.
func dockerResourceWait(c *ui.Context, m locales.Messages, tok theme.Tokens, d *dockerState, n int, none string) bool {
	switch {
	case d.resErr != nil:
		panelNote(c, tok, dockerErrText(m, d.resErr))
	case !d.resRead:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			panelNote(c, tok, m.MonitorWaiting())
		})
	case n == 0:
		panelNote(c, tok, none)
	default:
		return true
	}
	return false
}

// dockerCell is a cell of the volumes and the networks tables: one line
// of text, with the whole of it in a tooltip where the column may cut it
// short (none for an empty one).
func dockerCell(c *ui.Context, text, tip string, muted ui.Color) ui.Element {
	return ui.Text(c, text).FontSize(theme.Footnote).TextColor(muted).SingleLine().Tooltip(tip)
}

// volumesView is the volumes of the host: the name, where it is on the
// server, its driver and its scope. It is read only.
func (a *App) volumesView(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	d := a.docker
	vs := d.res.Volumes
	if !dockerResourceWait(c, m, tok, d, len(vs), m.DockerNoVolumes()) {
		return
	}
	// The columns share the room left over, as the images table's do. The
	// name and the mountpoint are the only ones that may be cut short,
	// and they are whole in a tooltip.
	cols := []ui.TableColumn{
		{Title: m.ColName(), MinWidth: 200},
		{Title: m.DockerColMountpoint(), MinWidth: 260},
		{Title: m.DockerColDriver(), MinWidth: 100},
		{Title: m.DockerColScope(), MinWidth: 90},
	}
	ui.Table(c.Key("volumes"), &d.volList, cols, len(vs), func(row, col int) {
		v := vs[row]
		ui.Row(c).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				dockerCell(c, v.Name, v.Name, tok.Text)
			case 1:
				dockerCell(c, orDash(m, v.Mountpoint), v.Mountpoint, tok.TextMuted)
			case 2:
				dockerCell(c, orDash(m, v.Driver), "", tok.TextMuted)
			case 3:
				dockerCell(c, orDash(m, v.Scope), "", tok.TextMuted)
			}
		})
	}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
}

// networksView is the networks of the host: the name, the address ranges
// it hands out, its ID, its driver and its scope. It is read only.
func (a *App) networksView(c *ui.Context, m locales.Messages, tok theme.Tokens) {
	d := a.docker
	ns := d.res.Networks
	if !dockerResourceWait(c, m, tok, d, len(ns), m.DockerNoNetworks()) {
		return
	}
	// The columns share the room left over, as the images table's do. The
	// name is the only one that may be cut short, and it is whole in a
	// tooltip.
	cols := []ui.TableColumn{
		{Title: m.ColName(), MinWidth: 200},
		{Title: m.DockerColSubnet(), MinWidth: 140},
		{Title: m.DockerColID(), MinWidth: 120},
		{Title: m.DockerColDriver(), MinWidth: 100},
		{Title: m.DockerColScope(), MinWidth: 90},
	}
	ui.Table(c.Key("networks"), &d.netList, cols, len(ns), func(row, col int) {
		n := ns[row]
		ui.Row(c).AlignItems(ui.Center).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			switch col {
			case 0:
				dockerCell(c, n.Name, n.Name, tok.Text)
			case 1:
				dockerCell(c, orDash(m, n.Subnet), n.Subnet, tok.TextMuted)
			case 2:
				dockerCell(c, shortID(n.ID), "", tok.TextMuted)
			case 3:
				dockerCell(c, orDash(m, n.Driver), "", tok.TextMuted)
			case 4:
				dockerCell(c, orDash(m, n.Scope), "", tok.TextMuted)
			}
		})
	}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
}

// dockerConfirm asks before a container or an image is removed, or a
// compose project is taken down.
func (a *App) dockerConfirm(c *ui.Context, m locales.Messages, r session.Runner) {
	d := a.docker
	if !d.confirm {
		return
	}
	if d.confirmDown != "" {
		// Taking a project down removes its containers and networks, so
		// it is asked about first, as removing a container is.
		down := ui.AlertDialog(c, &d.confirm, m.DockerComposeDown(), m.DockerComposeDownConfirm(d.confirmDown), m.Cancel(), m.DockerComposeDownButton()) == 1
		if down {
			a.composeDo(r, session.ComposeDown, d.confirmDown, d.confirmDownFiles)
		}
		if down || !d.confirm {
			d.confirmDown, d.confirmDownFiles = "", nil
		}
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
