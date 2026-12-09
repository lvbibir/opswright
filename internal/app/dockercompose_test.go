package app

import (
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lvbibir/opswright/internal/session"
	"golang.org/x/crypto/ssh"
)

// composeExec plays a server with Docker and Compose: the containers of
// the two projects "shop" and "blog", their listing, and the compose
// file of the first. It keeps the commands it was asked for.
type composeExec struct {
	mu      sync.Mutex
	actions []string
}

func (d *composeExec) run(ch ssh.Channel, cmd string) int {
	switch {
	// Reading a compose file needs no docker: it is a command of its own.
	case strings.Contains(cmd, "head -c"):
		io.WriteString(ch, "services:\n  web:\n    image: nginx:1.27\n")
		return 0
	case !strings.Contains(cmd, "command -v docker"):
		return 1
	case strings.Contains(cmd, "ps -a --no-trunc"):
		io.WriteString(ch, `@V 27.1.0
@D docker
@C
{"ID":"c0ffee000001","Names":"shop-web-1","Image":"nginx:1.27","State":"running","Status":"Up 2 hours","Ports":"0.0.0.0:80->80/tcp, [::]:80->80/tcp, 443->443/tcp, 8080->8080/tcp","RunningFor":"2 hours ago","Labels":"com.docker.compose.project=shop,com.docker.compose.service=web,com.docker.compose.project.config_files=/srv/shop/docker-compose.yml"}
{"ID":"c0ffee000002","Names":"shop-db-1","Image":"postgres:16","State":"exited","Status":"Exited (0) 3 days ago","Ports":"","RunningFor":"3 days ago","Labels":"com.docker.compose.project=shop,com.docker.compose.service=db,com.docker.compose.project.config_files=/srv/shop/docker-compose.yml"}
{"ID":"c0ffee000003","Names":"blog-web-1","Image":"nginx:1.27","State":"running","Status":"Up 5 minutes","Ports":"0.0.0.0:3000->3000/tcp, [::]:3000->3000/tcp","RunningFor":"5 minutes ago","Labels":"com.docker.compose.project=blog,com.docker.compose.service=web,com.docker.compose.project.config_files=/srv/blog/compose.yaml"}
@I
{"ID":"sha256:5ca1ab1e0000","Repository":"nginx","Tag":"1.27","Size":"187MB","CreatedSince":"3 weeks ago"}
`)
	case strings.Contains(cmd, "HostConfig.Memory"):
		io.WriteString(ch, "@S\n@L\n")
	case strings.Contains(cmd, "compose ls -a --format json"):
		io.WriteString(ch, `@P
[{"Name":"shop","Status":"running(1), exited(1)","ConfigFiles":"/srv/shop/docker-compose.yml"},
{"Name":"blog","Status":"running(1)","ConfigFiles":"/srv/blog/compose.yaml"}]
`)
	default:
		d.mu.Lock()
		d.actions = append(d.actions, cmd)
		d.mu.Unlock()
	}
	return 0
}

// composed reports whether the action verb ran on the project name,
// with the compose file it was started with.
func (d *composeExec) composed(verb, name, file string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.actions {
		if strings.Contains(c, `compose -p "$name" "$@" `+verb) &&
			strings.Contains(c, "-- "+session.ShellQuote(name)) && strings.Contains(c, session.ShellQuote(file)) {
			return true
		}
	}
	return false
}

// TestDockerCompose: the Compose view, beside the containers and the
// images, lists the projects of the host with the containers of their
// own, folded away until they are opened; a click on one of them opens
// its details; a right click on a project offers its configuration,
// which is read from the server, and what can be done to the whole
// project, taking it down being asked about first.
func TestDockerCompose(t *testing.T) {
	ex := &composeExec{}
	srv := startMetricSrv(t, ex.run)
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	connected(t, a, tt, srv)
	mustClick(t, tt, "Docker")
	tt.Frame()
	waitFor(t, tt, "the projects", func() bool {
		return a.docker.composeRead && len(a.docker.info.Containers) == 3
	})
	groups := session.ComposeGroups(a.docker.compose, a.docker.info.Containers)
	if len(groups) != 2 {
		t.Fatalf("projects %+v", groups)
	}
	p := groups[1]
	if p.Name != "shop" || len(p.Containers) != 2 || p.Running() != 1 {
		t.Fatalf("project %+v", p)
	}
	if !slices.Equal(p.ConfigFiles, []string{"/srv/shop/docker-compose.yml"}) {
		t.Errorf("config files %q", p.ConfigFiles)
	}
	// A view of its own, beside the containers and the images.
	mustClick(t, tt, "Compose (2)")
	tt.Frame()
	if a.docker.view != 1 {
		t.Fatalf("the Compose view did not open (view %d)", a.docker.view)
	}
	// Folded away at first: the view shows the projects, not their
	// containers, and says how many of them run.
	if len(a.docker.composeOpen) != 0 {
		t.Errorf("a project shows its containers before it is opened: %v", a.docker.composeOpen)
	}
	for _, s := range []string{"Name", "Status", "Config file", "shop", "Partly running (1/2)",
		"blog", "All running (1/1)"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %q", s, tt.Texts())
		}
	}
	// Both projects open at once: their rows share one parent, so each
	// container row has a key of its own (the Tester panics on two
	// elements under one parent given one key).
	mustClick(t, tt, "shop")
	mustClick(t, tt, "blog")
	tt.Frame()
	if !a.docker.composeOpen["shop"] || !a.docker.composeOpen["blog"] {
		t.Fatalf("the clicks did not open the projects: %v", a.docker.composeOpen)
	}
	// A container says the same things of itself: its service and name,
	// how it runs, what it uses while it runs (nothing, on this server)
	// and the ports it publishes, as the containers list shows them: the
	// first two in capsules, and one counting the rest.
	for _, s := range []string{"web", "shop-web-1", "Running", "80->80/tcp", "443->443/tcp", "+1", "db", "shop-db-1", "Exited",
		"blog-web-1", "3000->3000/tcp"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q: %q", s, tt.Texts())
		}
	}

	// A click on a container of a project opens its details, as a row of
	// the containers list does, and the project stays open.
	mustClick(t, tt, "shop-web-1")
	tt.Frame()
	if d := a.docker; !d.detailOpen || d.detailRef != "c0ffee000001" {
		t.Fatalf("the click opened %q (open %v), want the details of shop-web-1", d.detailRef, d.detailOpen)
	}
	if !a.docker.composeOpen["shop"] || !a.docker.composeOpen["blog"] {
		t.Errorf("the click folded a project: %v", a.docker.composeOpen)
	}
	a.docker.detailOpen = false
	tt.Frame()

	if err := tt.RightClick("shop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := []string{"View Config", "-", "Start", "Stop", "Restart", "-", "Take Down"}
	if got := menuOf(a); !slices.Equal(got, want) {
		t.Fatalf("menu %q, want %q", got, want)
	}
	if err := chooseMenu(a, tt, "View Config"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the configuration", func() bool { return a.docker.cfgOpen && !a.docker.cfgBusy })
	if a.docker.cfgName != "shop" || len(a.docker.cfgFiles) != 1 {
		t.Fatalf("configuration %+v", a.docker.cfgFiles)
	}
	if f := a.docker.cfgFiles[0]; f.Path != "/srv/shop/docker-compose.yml" || !strings.Contains(f.Text, "image: nginx:1.27") || f.Err != "" {
		t.Errorf("file %+v", f)
	}
	a.docker.cfgOpen = false
	tt.Frame()

	// The whole project is started at once, from the files it was started
	// with.
	if err := tt.RightClick("shop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := chooseMenu(a, tt, "Start"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "up", func() bool { return ex.composed("up -d", "shop", "/srv/shop/docker-compose.yml") })
	waitFor(t, tt, "done", func() bool { return a.docker.composeBusy == "" })

	// Taking a project down removes its containers, so it is asked about.
	if err := tt.RightClick("shop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := chooseMenu(a, tt, "Take Down"); err != nil {
		t.Fatal(err)
	}
	if !a.docker.confirm || a.docker.confirmDown != "shop" {
		t.Fatalf("taking down was not asked about (%v, %q)", a.docker.confirm, a.docker.confirmDown)
	}
	if !tt.HasText("Take down the project “shop”?") {
		t.Fatalf("no confirmation: %q", tt.Texts())
	}
	if ex.composed("down", "shop", "/srv/shop/docker-compose.yml") {
		t.Error("the project was taken down before it was confirmed")
	}
	mustClick(t, tt, "Take Down Project")
	waitFor(t, tt, "down", func() bool { return ex.composed("down", "shop", "/srv/shop/docker-compose.yml") })
	waitFor(t, tt, "done", func() bool { return a.docker.composeBusy == "" && a.docker.confirmDown == "" })
}

// TestComposeUsageText: what a project uses is what the readings of its
// running containers add up to; a container with no reading counts for
// nothing, and the limit is the sum only when every container that reads
// has one of its own, docker stats showing the host's memory as the
// limit of a container that has none.
func TestComposeUsageText(t *testing.T) {
	p := session.ComposeProject{Name: "shop", Containers: []session.Container{
		{ID: "a", State: "running"},
		{ID: "b", State: "running"},
		{ID: "c", State: "exited"},
	}}
	both := map[string]session.ContainerStats{
		"a": {ID: "a", CPU: "1.25%", MemUsage: "512MiB / 1GiB", MemLimit: 1 << 30},
		"b": {ID: "b", CPU: "2.5%", MemUsage: "1.5GiB / 2GiB", MemLimit: 2 << 30},
	}
	if got := composeUsageText(p, both); got != "3.8% · 2GiB / 3GiB" {
		t.Errorf("text %q", got)
	}
	// One container of the two has no limit of its own: the sum of the
	// limits there are says nothing of the project.
	unlimited := map[string]session.ContainerStats{
		"a": both["a"],
		"b": {ID: "b", CPU: "2.5%", MemUsage: "1.5GiB / 7.6GiB"},
	}
	if got := composeUsageText(p, unlimited); got != "3.8% · 2GiB" {
		t.Errorf("text %q", got)
	}
	// A container that does not run has no reading, and a project whose
	// containers have none says nothing.
	if got := composeUsageText(p, nil); got != "" {
		t.Errorf("text %q", got)
	}
	// A reading that holds no figure is left out of what it is a part of.
	partial := map[string]session.ContainerStats{
		"a": {ID: "a", CPU: "—", MemUsage: "512MiB / 1GiB", MemLimit: 1 << 30},
		"b": {ID: "b", CPU: "2.5%", MemUsage: "—", MemLimit: 1 << 30},
	}
	if got := composeUsageText(p, partial); got != "2.5% · 512MiB / 2GiB" {
		t.Errorf("text %q", got)
	}
}

// TestComposeFilesShort: the compose files of a project are shown as the
// directory they share and their names, and as their paths when they are
// not all in one directory or have no directory at all.
func TestComposeFilesShort(t *testing.T) {
	for _, c := range []struct {
		files []string
		want  string
	}{
		{nil, ""},
		{[]string{"/srv/shop/docker-compose.yml"}, "/srv/shop · docker-compose.yml"},
		{[]string{"/srv/shop/compose.yml", "/srv/shop/override.yml"}, "/srv/shop · compose.yml, override.yml"},
		{[]string{"/srv/shop/compose.yml", "/srv/other/override.yml"}, "/srv/shop/compose.yml, /srv/other/override.yml"},
		{[]string{"compose.yml", "override.yml"}, "compose.yml, override.yml"},
	} {
		if got := composeFilesShort(c.files); got != c.want {
			t.Errorf("composeFilesShort(%q) = %q, want %q", c.files, got, c.want)
		}
	}
}
