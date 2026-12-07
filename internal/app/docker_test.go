package app

import (
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/session"
	"golang.org/x/crypto/ssh"
)

// dockerExec plays a server with Docker: two containers and an image, the
// readings of the running one, and the logs of any container. It keeps the
// actions it was asked for.
type dockerExec struct {
	mu      sync.Mutex
	actions []string
	missing bool
}

func (d *dockerExec) run(ch ssh.Channel, cmd string) int {
	if !strings.Contains(cmd, "command -v docker") {
		return 1
	}
	if d.missing {
		return 127
	}
	switch {
	case strings.Contains(cmd, "image inspect"):
		io.WriteString(ch, `@J
[{"Id":"sha256:5ca1ab1e0000","RepoTags":["nginx:1.27"],"Os":"linux","Architecture":"amd64","Config":{"Cmd":["nginx","-g","daemon off;"]},"RootFS":{"Layers":["sha256:a"]}}]
@H
{"ID":"sha256:5ca1ab1e0000","CreatedBy":"CMD [\"nginx\"]","CreatedSince":"3 weeks ago","Size":"0B"}
@C
{"ID":"c0ffee000001","Names":"web","Image":"nginx:1.27","State":"running","Status":"Up 2 hours"}
`)
	case strings.Contains(cmd, "ps -a --no-trunc"):
		io.WriteString(ch, `@V 27.1.0
@D docker
@C
{"ID":"c0ffee000001","Names":"web","Image":"nginx:1.27","State":"running","Status":"Up 2 hours","Ports":"0.0.0.0:80->80/tcp","RunningFor":"2 hours ago"}
{"ID":"c0ffee000002","Names":"db","Image":"postgres:16","State":"exited","Status":"Exited (0) 3 days ago","Ports":"","RunningFor":"3 days ago"}
@I
{"ID":"sha256:5ca1ab1e0000","Repository":"nginx","Tag":"1.27","Size":"187MB","CreatedSince":"3 weeks ago"}
`)
	case strings.Contains(cmd, "network ls"):
		io.WriteString(ch, `@N
{"ID":"f8140e66cacf","Name":"blog_blog_net","Driver":"bridge","Scope":"local"}
{"ID":"535279496aa8","Name":"host","Driver":"host","Scope":"local"}
@S
blog_blog_net 172.19.0.0/16
host
@V
{"Name":"db","Driver":"local","Mountpoint":"/var/lib/docker/volumes/db/_data","Scope":"local"}
`)
	case strings.Contains(cmd, "logs --tail"):
		io.WriteString(ch, "listening on :80\n")
	// The readings and the memory limits are one command, told apart from
	// the details by what it asks inspect for.
	case strings.Contains(cmd, "HostConfig.Memory"):
		io.WriteString(ch, `@S
{"ID":"c0ffee000001","CPUPerc":"3.50%","MemPerc":"1.20%","MemUsage":"24MiB / 512MiB","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}
@L
c0ffee000001 536870912
c0ffee000002 0
`)
	case strings.Contains(cmd, "inspect --type container"):
		io.WriteString(ch, `@J
[{"Id":"c0ffee000001","Name":"/web","Path":"nginx","Args":["-g","daemon off;"],"State":{"Status":"running","Pid":42},
"Config":{"Env":["PATH=/usr/bin"],"Image":"nginx:1.27"},"Mounts":[{"Type":"volume","Name":"html","Destination":"/usr/share/nginx/html","RW":true}]}]
@S
{"CPUPerc":"3.50%","MemPerc":"1.20%","MemUsage":"24MiB / 1.9GiB","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}
@T
PID USER %CPU %MEM ELAPSED COMMAND
42 root 0.0 0.1 01:02 nginx: master process nginx -g daemon off;
`)
	default:
		d.mu.Lock()
		d.actions = append(d.actions, cmd)
		d.mu.Unlock()
	}
	return 0
}

// did reports whether the action ran with the reference: the action is in
// the script, the reference an argument of the command line.
func (d *dockerExec) did(action, ref string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.actions {
		if strings.Contains(c, "$D "+action+` "$1"`) && strings.Contains(c, "-- "+session.ShellQuote(ref)) {
			return true
		}
	}
	return false
}

// TestDockerPanel: the Docker panel lists the containers and the images;
// a right click opens the app's own menu of a row, a click its details,
// read from docker inspect, stats and top for a container, image inspect,
// history and the containers made from it for an image; the containers
// are stopped, removed and their logs read, and the images removed.
func TestDockerPanel(t *testing.T) {
	ex := &dockerExec{}
	srv := startMetricSrv(t, ex.run)
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	connected(t, a, tt, srv)
	cn := a.focused()
	mustClick(t, tt, "Docker")
	tt.Frame()
	if !a.docker.open || a.docker.cn != cn {
		t.Fatal("the window did not open on the focused session")
	}
	waitFor(t, tt, "the containers", func() bool { return tt.HasText("web") && tt.HasText("db") })
	for _, s := range []string{"Containers (2)", "Images (1)", "nginx:1.27", "Up 2 hours", "80->80/tcp", "Select a container to manage it."} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %q", s, tt.Texts())
		}
	}
	// The CPU and memory columns are docker stats' own reading: the
	// running container has one, the exited one none.
	waitFor(t, tt, "the readings", func() bool { _, ok := a.docker.stats["c0ffee000001"]; return ok })
	if st := a.docker.stats["c0ffee000001"]; st.CPU != "3.50%" || st.MemLimit != 536870912 {
		t.Errorf("readings %+v", st)
	}
	if _, ok := a.docker.stats["c0ffee000002"]; ok {
		t.Error("an exited container has a reading")
	}

	if err := tt.RightClick("db"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := []string{"Details", "-", "Start", "Restart", "Pause", "-", "Logs", "Open Shell in Container", "-", "Remove Container"}
	if got := menuOf(a); !slices.Equal(got, want) || a.docker.detailOpen {
		t.Fatalf("menu %q (details open %v), want %q", got, a.docker.detailOpen, want)
	}
	if err := chooseMenu(a, tt, "Start"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "start", func() bool { return ex.did("start", "c0ffee000002") })
	waitFor(t, tt, "done", func() bool { return a.docker.busy == "" })

	mustClick(t, tt, "web")
	tt.Frame()
	if d := a.docker; !d.detailOpen || d.detailRef != "c0ffee000001" || d.ctrSel != 0 {
		t.Fatalf("the click opened %q (open %v, row %d)", d.detailRef, d.detailOpen, d.ctrSel)
	}
	waitFor(t, tt, "the details", func() bool { return a.docker.detailRead })
	det := a.docker.detail
	if det.Inspect.Command() != "nginx -g daemon off;" || det.Inspect.State.Pid != 42 || len(det.Inspect.Mounts) != 1 {
		t.Errorf("inspect %+v", det.Inspect)
	}
	if det.Stats == nil || det.Stats.PIDs != "3" || session.Percent(det.Stats.CPU) != 3.5 {
		t.Errorf("stats %+v", det.Stats)
	}
	if len(det.Top.Rows) != 1 || det.Top.Rows[0][5] != "nginx: master process nginx -g daemon off;" {
		t.Errorf("top %+v", det.Top)
	}
	mustClick(t, tt, "Stop")
	waitFor(t, tt, "stop", func() bool { return ex.did("stop", "c0ffee000001") })
	waitFor(t, tt, "done", func() bool { return a.docker.busy == "" })

	mustClick(t, tt, "Logs")
	waitFor(t, tt, "the logs", func() bool { return tt.HasText("Logs of web") && tt.HasText("listening on :80\n") })
	a.docker.logsOpen = false
	tt.Frame()

	mustClick(t, tt, "Remove Container")
	tt.Frame()
	if !tt.HasText("Remove the container “web”? It is stopped first, and its data that is not in a volume is lost.") {
		t.Fatalf("no confirmation: %q", tt.Texts())
	}
	mustClick(t, tt, "Delete")
	waitFor(t, tt, "rm", func() bool { return ex.did("rm -f", "c0ffee000001") })
	waitFor(t, tt, "done", func() bool { return a.docker.busy == "" })

	// Closed, the details leave no row chosen, so a click opens them again.
	a.docker.detailOpen = false
	tt.Frame()
	if a.docker.ctrSel != -1 {
		t.Errorf("row %d still chosen", a.docker.ctrSel)
	}

	a.docker.view = 2
	tt.Frame()
	if !tt.HasText("187MB") || !tt.HasText("3 weeks ago") {
		t.Fatalf("images: %q", tt.Texts())
	}
	if err := tt.RightClick("187MB"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := menuOf(a); !slices.Equal(got, []string{"Details", "-", "Remove Image"}) {
		t.Fatalf("image menu %q", got)
	}
	if err := chooseMenu(a, tt, "Details"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the image", func() bool { return a.docker.imgRead })
	img := a.docker.img
	if img.Inspect.Platform() != "linux/amd64" || len(img.History) != 1 || len(img.Containers) != 1 || img.Containers[0].Name != "web" {
		t.Errorf("image %+v", img)
	}
	a.docker.imgOpen = false
	tt.Frame()
	mustClick(t, tt, "187MB")
	tt.Frame()
	if !a.docker.imgOpen || a.docker.imgRef != "sha256:5ca1ab1e0000" {
		t.Fatalf("the click opened %q (open %v)", a.docker.imgRef, a.docker.imgOpen)
	}
	mustClick(t, tt, "Remove Image")
	tt.Frame()
	mustClick(t, tt, "Delete")
	waitFor(t, tt, "rmi", func() bool { return ex.did("rmi", "sha256:5ca1ab1e0000") })
}

// TestDockerResources: the Docker window reads the networks and the
// volumes of the host beside its containers and its images, and each of
// them has a view of its own.
func TestDockerResources(t *testing.T) {
	ex := &dockerExec{}
	srv := startMetricSrv(t, ex.run)
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	connected(t, a, tt, srv)
	a.ToggleDocker()
	tt.Frame()
	waitFor(t, tt, "the networks and the volumes", func() bool { return a.docker.resRead })
	res := a.docker.res
	if len(res.Networks) != 2 || len(res.Volumes) != 1 {
		t.Fatalf("%+v", res)
	}
	if n := res.Networks[0]; n.Name != "blog_blog_net" || n.Subnet != "172.19.0.0/16" || n.Driver != "bridge" || n.Scope != "local" {
		t.Errorf("blog_blog_net %+v", n)
	}
	if n := res.Networks[1]; n.Name != "host" || n.Subnet != "" {
		t.Errorf("host %+v", n)
	}
	if v := res.Volumes[0]; v.Name != "db" || v.Mountpoint != "/var/lib/docker/volumes/db/_data" {
		t.Errorf("db %+v", v)
	}
	// The views of the volumes, the networks and the images draw from
	// what was read.
	for _, view := range []int{3, 4, 2} {
		a.docker.view = view
		tt.Frame()
	}
}

// TestDockerCells: the words the container list shows for a container's
// memory and its ports.
func TestDockerCells(t *testing.T) {
	for _, c := range []struct {
		usage string
		limit int64
		want  string
	}{
		{"24MiB / 15.6GiB", 0, "24MiB"},                     // no limit of its own
		{"1.944GiB / 512MiB", 536870912, "1.9GiB / 512MiB"}, // its own limit
		{"7.653GiB / 15.6GiB", 536870912, "7.7GiB / 15.6GiB"},
		{"24.53MiB / 15.6GiB", 0, "24.5MiB"},
		{"0B / 15.6GiB", 0, "0B"},
	} {
		if got := dockerMem(c.usage, c.limit); got != c.want {
			t.Errorf("dockerMem(%q, %d) = %q, want %q", c.usage, c.limit, got, c.want)
		}
	}
	for _, c := range []struct{ ports, want string }{
		{"0.0.0.0:443->443/tcp", "443->443/tcp"},
		{"0.0.0.0:443->443/tcp, :::443->443/tcp", "443->443/tcp"},
		{"0.0.0.0:8000->8000/tcp, [::]:8000->8000/tcp", "8000->8000/tcp"},
		{"127.0.0.1:8080->80/tcp, 80/tcp", "127.0.0.1:8080->80/tcp, 80/tcp"},
		{"", ""},
	} {
		if got := dockerPortsShort(c.ports); got != c.want {
			t.Errorf("dockerPortsShort(%q) = %q, want %q", c.ports, got, c.want)
		}
	}
	for _, c := range []struct {
		size string
		want float64
	}{
		{"24MiB", 24 * 1024 * 1024},
		{"1.944GiB", 1.944 * 1024 * 1024 * 1024},
		{"0B", 0},
		{"—", -1},     // no reading
		{"512kB", -1}, // docker stats prints binary units only
	} {
		if got := dockerBytes(c.size); got != c.want {
			t.Errorf("dockerBytes(%q) = %v, want %v", c.size, got, c.want)
		}
	}
	for _, c := range []struct {
		bytes float64
		want  string
	}{
		{0, "0B"},
		{512, "512B"},
		{1.5 * 1024 * 1024, "1.5MiB"},
		{2 * 1024 * 1024 * 1024, "2GiB"},
		{1.944 * 1024 * 1024 * 1024, "1.9GiB"},
	} {
		if got := dockerBytesText(c.bytes); got != c.want {
			t.Errorf("dockerBytesText(%v) = %q, want %q", c.bytes, got, c.want)
		}
	}
}

// TestDockerSort: the container list keeps docker's own order until a
// header is clicked; then it sorts by that column, CPU and memory as
// numbers, and what has no value there stays last whichever way it sorts.
func TestDockerSort(t *testing.T) {
	rows := func() []ctrRow {
		return []ctrRow{
			{ct: session.Container{Name: "b", Image: "nginx", Status: "Up 2 days"}, cpu: "3.50%", mem: "24MiB / 512MiB"},
			{ct: session.Container{Name: "A", Image: "Redis", Status: "Exited (0)"}, cpu: "—", mem: "—"},
			{ct: session.Container{Name: "c", Image: "alpine", Status: "Up 5 minutes"}, cpu: "12.00%", mem: "1.5GiB / 2GiB"},
		}
	}
	names := func(rs []ctrRow) []string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = r.ct.Name
		}
		return out
	}
	for _, c := range []struct {
		by   ui.SortOrder
		want []string
	}{
		{ui.SortOrder{}, []string{"b", "A", "c"}},               // docker's own order
		{ui.SortOrder{Column: "name"}, []string{"A", "b", "c"}}, // ignoring case
		{ui.SortOrder{Column: "name", Descending: true}, []string{"c", "b", "A"}},
		{ui.SortOrder{Column: "cpu"}, []string{"b", "c", "A"}}, // 3.5% before 12%
		{ui.SortOrder{Column: "cpu", Descending: true}, []string{"c", "b", "A"}},
		{ui.SortOrder{Column: "mem"}, []string{"b", "c", "A"}}, // 24MiB before 1.5GiB
		{ui.SortOrder{Column: "mem", Descending: true}, []string{"c", "b", "A"}},
	} {
		rs := rows()
		sortCtrRows(rs, c.by)
		if got := names(rs); !slices.Equal(got, c.want) {
			t.Errorf("sorted by %+v: %q, want %q", c.by, got, c.want)
		}
	}
}

// TestDockerShell: opening a shell in a container opens a terminal on its
// host that runs docker exec once connected.
func TestDockerShell(t *testing.T) {
	ex := &dockerExec{}
	srv := startMetricSrv(t, ex.run)
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	connected(t, a, tt, srv)
	a.ToggleDocker()
	tt.Frame()
	waitFor(t, tt, "the containers", func() bool { return tt.HasText("web") })
	a.openContainer(a.docker.info.Containers[0])
	tt.Frame()
	tabs := len(a.ws.Tabs)
	mustClick(t, tt, "Open Shell in Container")
	if len(a.ws.Tabs) != tabs+1 || a.docker.detailOpen {
		t.Fatalf("tabs %d, want %d; details open %v", len(a.ws.Tabs), tabs+1, a.docker.detailOpen)
	}
	cn := a.focused()
	waitFor(t, tt, "connected", func() bool { return cn.s.Status().State == session.Connected })
	waitFor(t, tt, "the command", func() bool {
		return startOnce(cn) == "" && strings.Contains(cn.s.Term.ScreenText(), "docker exec -it c0ffee000001")
	})
}

// TestDockerMissing: a server without Docker says so.
func TestDockerMissing(t *testing.T) {
	srv := startMetricSrv(t, (&dockerExec{missing: true}).run)
	a, tt := newTestApp(t)
	connected(t, a, tt, srv)
	a.ToggleDocker()
	tt.Frame()
	waitFor(t, tt, "the note", func() bool { return tt.HasText("Docker is not installed on this server.") })
}

// TestDockerShellLocal: opening a shell in a container on a local WSL
// shell opens a local terminal of that distribution, which is given docker
// exec once its own shell is at its prompt (a local session's
// Options.Start), as an SSH host's is. Windows has no shell here to run it
// in: the local session's Options.Start is verified on Windows itself.
func TestDockerShellLocal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this computer's own shell is a Unix shell only off Windows")
	}
	withShells(t, session.Shell{ID: "wsl:Ubuntu", Name: "WSL · Ubuntu", Path: "/bin/sh", Unix: true})
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	a.docker = &dockerState{}
	id, err := a.OpenLocalTerminal()
	cn := shellPane(t, a, id, err)
	waitFor(t, tt, "connected", func() bool { return cn.s.Status().State == session.Connected })

	tabs := len(a.ws.Tabs)
	a.dockerShell(cn.host.ID, "c0ffee000001")
	tt.Frame()
	if len(a.ws.Tabs) != tabs+1 {
		t.Fatalf("tabs %d, want %d", len(a.ws.Tabs), tabs+1)
	}
	shell := a.focused()
	if shell == cn || shell.host.ID != cn.host.ID {
		t.Fatalf("opened %q, want another pane of %q", shell.host.ID, cn.host.ID)
	}
	waitFor(t, tt, "connected", func() bool { return shell.s.Status().State == session.Connected })
	waitFor(t, tt, "the command", func() bool {
		return startOnce(shell) == "" && strings.Contains(shell.s.Term.ScreenText(), "docker exec -it c0ffee000001")
	})
}
