package session

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeDocker puts a docker on PATH that answers as script says, and
// returns the environment to run under.
func fakeDocker(t *testing.T, script string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	// sudo must not be found, so that a refusal is not tried again with it:
	// PATH has only the fake docker and grep, as /usr/bin holds sudo, which
	// needs no password on CI runners.
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(grep, filepath.Join(dir, "grep")); err != nil {
		t.Fatal(err)
	}
	return []string{"PATH=" + dir}
}

// TestDockerListScript runs the list script on a fake docker and reads
// the containers and images it prints.
func TestDockerListScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
ps) echo '{"ID":"abc123","Names":"web","Image":"nginx:1.27","State":"running","Status":"Up 2 hours","Ports":"0.0.0.0:80->80/tcp","RunningFor":"2 hours ago"}'
    echo '{"ID":"def456","Names":"job","Image":"busybox","State":"exited","Status":"Exited (0) 1 day ago"}';;
images) echo '{"ID":"sha1","Repository":"nginx","Tag":"1.27","Size":"192MB","CreatedSince":"3 weeks ago"}'
    echo '{"ID":"sha2","Repository":"<none>","Tag":"<none>","Size":"5MB"}';;
esac`)
	cmd := exec.Command("sh", "-c", dockerListScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerList(out)
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "27.1.0" || len(d.Containers) != 2 || len(d.Images) != 2 {
		t.Fatalf("%+v", d)
	}
	if c := d.Containers[0]; c.Name != "web" || c.Image != "nginx:1.27" || !c.Running() || c.Ports == "" {
		t.Errorf("web %+v", c)
	}
	if d.Containers[1].Running() {
		t.Error("an exited container runs")
	}
	if d.Images[0].Ref() != "nginx:1.27" || d.Images[1].Ref() != "sha2" {
		t.Errorf("refs %q %q", d.Images[0].Ref(), d.Images[1].Ref())
	}
}

// TestDockerListScriptNoState: a docker whose ps prints no State — 19.03
// and older leave it out of {{json .}} — has the states of its containers
// read from their Status.
func TestDockerListScriptNoState(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 19.03.15;;
ps) echo '{"ID":"abc123","Names":"web","Image":"nginx","Status":"Up 5 days (healthy)"}'
    echo '{"ID":"def456","Names":"job","Image":"busybox","Status":"Exited (0) 1 day ago"}'
    echo '{"ID":"ghi789","Names":"held","Image":"busybox","Status":"Up 2 hours (Paused)"}'
    echo '{"ID":"jkl012","Names":"loop","Image":"busybox","Status":"Restarting (1) 5 seconds ago"}'
    echo '{"ID":"mno345","Names":"new","Image":"busybox","Status":"Created"}';;
images) ;;
esac`)
	cmd := exec.Command("sh", "-c", dockerListScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerList(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		state   string
		running bool
	}{
		{"running", true}, {"exited", false}, {"paused", true}, {"restarting", true}, {"created", false},
	}
	if len(d.Containers) != len(want) {
		t.Fatalf("%+v", d.Containers)
	}
	for i, w := range want {
		c := d.Containers[i]
		if c.State != w.state || c.Running() != w.running {
			t.Errorf("%s: state %q running %v, want %q %v", c.Name, c.State, c.Running(), w.state, w.running)
		}
	}
}

// TestContainerStateOf: a State docker printed itself stands, and one it
// did not print is read from the Status.
func TestContainerStateOf(t *testing.T) {
	for _, tc := range []struct{ state, status, want string }{
		{"running", "Up 2 hours", "running"},
		{"paused", "Up 2 hours", "paused"},
		{"exited", "Up 2 hours", "exited"},
		{"removing", "Removal In Progress", "removing"},
		{"", "Up 5 days (healthy)", "running"},
		{"", "Up 5 days (unhealthy)", "running"},
		{"", "Up 5 seconds (health: starting)", "running"},
		{"", "Up 2 hours (Paused)", "paused"},
		{"", "Restarting (1) 5 seconds ago", "restarting"},
		{"", "Exited (0) 1 day ago", "exited"},
		{"", "Created", "created"},
		{"", "Dead", "dead"},
		{"", "Removal In Progress", ""},
		{"", "", ""},
	} {
		if got := (Container{State: tc.state, Status: tc.status}).stateOf(); got != tc.want {
			t.Errorf("state %q status %q: %q, want %q", tc.state, tc.status, got, tc.want)
		}
	}
}

// TestDockerImageContainersState: the containers an image lists have
// their state read the same way.
func TestDockerImageContainersState(t *testing.T) {
	out := []byte("@J\n[{\"Id\":\"sha256:5ca1ab1e\"}]\n@H\n@C\n{\"ID\":\"c1\",\"Names\":\"web\",\"Status\":\"Up 2 hours (Paused)\"}\n")
	d, err := ParseDockerImage(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Containers) != 1 || d.Containers[0].State != "paused" || !d.Containers[0].Running() {
		t.Errorf("%+v", d.Containers)
	}
}

// TestDockerResourceScript runs the resource script on a fake docker and
// reads the networks, the subnets an inspect adds to them and the
// volumes it prints.
func TestDockerResourceScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
network) case "$*" in
  *inspect*) echo "blog_blog_net 172.19.0.0/16 fd00:dead::/64 "
    echo "host ";;
  *-q*) echo f8140e66cacf
    echo 535279496aa8;;
  *) echo '{"ID":"f8140e66cacf","Name":"blog_blog_net","Driver":"bridge","Scope":"local"}'
    echo '{"ID":"535279496aa8","Name":"host","Driver":"host","Scope":"local"}';;
  esac;;
volume) echo '{"Name":"db","Driver":"local","Mountpoint":"/var/lib/docker/volumes/db/_data","Scope":"local"}'
    echo '{"Name":"cache","Driver":"local","Mountpoint":"/var/lib/docker/volumes/cache/_data"}';;
esac`)
	cmd := exec.Command("sh", "-c", dockerResourceScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerResources(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Networks) != 2 || len(d.Volumes) != 2 {
		t.Fatalf("%+v", d)
	}
	// A network hands out every range it has, and one with no IPAM of its
	// own (host, none) has none.
	if n := d.Networks[0]; n.Name != "blog_blog_net" || n.Driver != "bridge" || n.Scope != "local" ||
		n.ID != "f8140e66cacf" || n.Subnet != "172.19.0.0/16, fd00:dead::/64" {
		t.Errorf("blog_blog_net %+v", n)
	}
	if n := d.Networks[1]; n.Name != "host" || n.Subnet != "" {
		t.Errorf("host %+v", n)
	}
	if v := d.Volumes[0]; v.Name != "db" || v.Mountpoint != "/var/lib/docker/volumes/db/_data" || v.Scope != "local" {
		t.Errorf("db %+v", v)
	}
	if v := d.Volumes[1]; v.Name != "cache" || v.Scope != "" {
		t.Errorf("cache %+v", v)
	}
}

// TestDockerResourceScriptNoSubnets: a server whose networks cannot be
// inspected still lists them, without their subnets.
func TestDockerResourceScriptNoSubnets(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
network) case "$*" in
  *inspect*) echo "Error: no such network" >&2; exit 1;;
  *-q*) echo 535279496aa8;;
  *) echo '{"ID":"535279496aa8","Name":"bridge","Driver":"bridge","Scope":"local"}';;
  esac;;
volume) ;;
esac`)
	cmd := exec.Command("sh", "-c", dockerResourceScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerResources(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Networks) != 1 || d.Networks[0].Name != "bridge" || d.Networks[0].Subnet != "" || len(d.Volumes) != 0 {
		t.Errorf("%+v", d)
	}
	if _, err := ParseDockerResources([]byte("Error: something went wrong\n")); err == nil {
		t.Error("output without a listing read")
	}
}

// TestDockerResourceScriptEmpty: a server with no network and no volume
// reads as empty. The inspect it has nothing to ask about fails on its
// own, and nothing of it reaches the script's stderr, which a reading
// takes for a failure.
func TestDockerResourceScriptEmpty(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
network) case "$*" in
  *inspect*) echo "requires at least 1 argument" >&2; exit 1;;
  esac;;
esac`)
	cmd := exec.Command("sh", "-c", dockerResourceScript)
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, errb.String())
	}
	if errb.Len() != 0 {
		t.Errorf("the script wrote to stderr: %s", errb.String())
	}
	d, err := ParseDockerResources(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Networks) != 0 || len(d.Volumes) != 0 {
		t.Errorf("%+v", d)
	}
}

// TestDockerScriptExits: no docker is 127, a daemon that refuses the
// user (and no sudo) 77.
func TestDockerScriptExits(t *testing.T) {
	run := func(env []string) int {
		cmd := exec.Command("sh", "-c", dockerListScript)
		cmd.Env = env
		err := cmd.Run()
		if e, ok := err.(*exec.ExitError); ok {
			return e.ExitCode()
		}
		return 0
	}
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	if code := run([]string{"PATH=" + t.TempDir()}); code != 127 {
		t.Errorf("no docker: %d", code)
	}
	denied := fakeDocker(t, `echo "permission denied while trying to connect to the Docker daemon socket" >&2; exit 1`)
	if code := run(denied); code != 77 {
		t.Errorf("denied: %d", code)
	}
}

func TestDockerCommand(t *testing.T) {
	if s := DockerCommand(DockerStop, "web"); !strings.HasSuffix(s, `$D stop "$1"`) {
		t.Errorf("stop: %q", s)
	}
	for _, bad := range []string{"", "web; rm -rf /", "$(id)", "a b", "'x'", "-rf"} {
		if DockerCommand(DockerStop, bad) != "" {
			t.Errorf("%q let through", bad)
		}
	}
	if DockerCommand("exec", "web") != "" {
		t.Error("an unknown action let through")
	}
	if !DockerRefOK("registry.example.com:5000/team/app:1.2@sha256:abcd") {
		t.Error("a full image reference refused")
	}
}

// TestDockerDetailScript runs the detail script on a fake docker: a
// running container's inspect, stats and processes, whose commands keep
// their spaces.
func TestDockerDetailScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
inspect) case "$*" in
  *State.Running*) echo true;;
  *) echo '[{"Id":"abc123","Name":"/web","Path":"nginx","Args":["-g","daemon off;"],"RestartCount":2,
  "State":{"Status":"running","Pid":42,"Health":{"Status":"healthy"}},
  "Config":{"Env":["A=1"],"Image":"nginx:1.27","Labels":{"k":"v"}},
  "HostConfig":{"RestartPolicy":{"Name":"always"},"Memory":536870912},
  "Mounts":[{"Type":"bind","Source":"/srv","Destination":"/usr/share/nginx/html","RW":false}],
  "NetworkSettings":{"Networks":{"web":{"IPAddress":"172.18.0.2"},"bridge":{"IPAddress":"172.17.0.2"}}}}]';;
  esac;;
stats) echo '{"CPUPerc":"12.50%","MemPerc":"1.20%","MemUsage":"24MiB / 1.9GiB","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}';;
top) echo 'PID USER %CPU %MEM ELAPSED COMMAND'
    echo '42 root 0.0 0.1 01:02 nginx: master process nginx -g daemon off;'
    echo '50 101 0.1 0.2 01:01 nginx: worker process';;
esac`)
	cmd := exec.Command("sh", "-c", dockerDetailScript, "_", "web")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerDetail(out)
	if err != nil {
		t.Fatal(err)
	}
	in := d.Inspect
	if in.ID != "abc123" || in.Command() != "nginx -g daemon off;" || in.Restart != 2 || in.State.Health == nil ||
		in.HostConfig.RestartPolicy.Name != "always" || len(in.Mounts) != 1 || in.Config.Labels["k"] != "v" {
		t.Errorf("inspect %+v", in)
	}
	if ns := in.Nets(); len(ns) != 2 || ns[0].Name != "bridge" || ns[1].IP != "172.18.0.2" {
		t.Errorf("networks %+v", ns)
	}
	if d.Stats == nil || Percent(d.Stats.CPU) != 12.5 || d.Stats.PIDs != "3" {
		t.Errorf("stats %+v", d.Stats)
	}
	if len(d.Top.Titles) != 6 || len(d.Top.Rows) != 2 {
		t.Fatalf("top %+v", d.Top)
	}
	if r := d.Top.Rows[0]; len(r) != 6 || r[5] != "nginx: master process nginx -g daemon off;" {
		t.Errorf("first process %q", r)
	}
}

// TestDockerDetailStopped: a stopped container has its inspect, and no
// stats or processes are asked for.
func TestDockerDetailStopped(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
inspect) case "$*" in
  *State.Running*) echo false;;
  *) echo '[{"Id":"def456","Name":"/job","State":{"Status":"exited","ExitCode":1}}]';;
  esac;;
stats|top) echo "asked $1" >&2; exit 1;;
esac`)
	cmd := exec.Command("sh", "-c", dockerDetailScript, "_", "job")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerDetail(out)
	if err != nil {
		t.Fatal(err)
	}
	if d.Inspect.State.ExitCode != 1 || d.Stats != nil || len(d.Top.Rows) != 0 {
		t.Errorf("%+v", d)
	}
	if Percent("n/a") != -1 || Percent("--") != -1 {
		t.Error("a missing percentage read as a number")
	}
}

// TestDockerStatsScript runs the stats script on a fake docker: one
// reading a running container with the memory it was given, and none for
// a container docker stats did not report.
func TestDockerStatsScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
stats) echo '{"ID":"c0ffee000001","CPUPerc":"3.50%","MemPerc":"1.20%","MemUsage":"24MiB / 512MiB","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}'
    echo '{"ID":"c0ffee000002","CPUPerc":"0.00%","MemPerc":"0.50%","MemUsage":"8MiB / 15.6GiB","NetIO":"0B / 0B","BlockIO":"0B / 0B","PIDs":"1"}';;
ps) echo c0ffee000001; echo c0ffee000002;;
inspect) echo "c0ffee000001 536870912"; echo "c0ffee000002 0";;
esac`)
	cmd := exec.Command("sh", "-c", dockerStatsScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	stats := ParseDockerStats(out)
	if len(stats) != 2 {
		t.Fatalf("%+v", stats)
	}
	if st := stats["c0ffee000001"]; st.CPU != "3.50%" || st.MemUsage != "24MiB / 512MiB" || st.MemLimit != 536870912 {
		t.Errorf("web %+v", st)
	}
	if st := stats["c0ffee000002"]; Percent(st.Mem) != 0.5 || st.MemLimit != 0 {
		t.Errorf("db %+v", st)
	}
	if _, ok := stats["deadbeef0000"]; ok {
		t.Error("a container docker stats did not report has a reading")
	}
	if got := ParseDockerStats([]byte("Error: something went wrong\n")); len(got) != 0 {
		t.Errorf("output without a reading: %+v", got)
	}
}

// TestDockerImageScript runs the image script on a fake docker: the
// image's inspect, its build steps and the containers made from it.
func TestDockerImageScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
image) echo '[{"Id":"sha256:5ca1ab1e","RepoTags":["nginx:1.27"],"Os":"linux","Architecture":"arm64","Variant":"v8","Size":192000000,
  "Config":{"Cmd":["nginx","-g","daemon off;"],"ExposedPorts":{"80/tcp":{}}},"RootFS":{"Layers":["sha256:a","sha256:b"]}}]';;
history) echo '{"ID":"sha256:5ca1ab1e","CreatedBy":"/bin/sh -c #(nop)  CMD [\"nginx\"]","CreatedSince":"3 weeks ago","Size":"0B"}'
    echo '{"ID":"<missing>","CreatedBy":"RUN /bin/sh -c apt-get update # buildkit","CreatedSince":"3 weeks ago","Size":"60MB"}';;
ps) case "$*" in *ancestor=sha256:5ca1ab1e*) echo '{"ID":"c1","Names":"web","Image":"nginx:1.27","State":"running","Status":"Up"}';; esac;;
esac`)
	cmd := exec.Command("sh", "-c", dockerImageScript, "_", "sha256:5ca1ab1e")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := ParseDockerImage(out)
	if err != nil {
		t.Fatal(err)
	}
	if in := d.Inspect; in.ID != "sha256:5ca1ab1e" || in.Platform() != "linux/arm64/v8" || len(in.RootFS.Layers) != 2 || len(in.Config.ExposedPorts) != 1 {
		t.Errorf("inspect %+v", in)
	}
	if len(d.History) != 2 || d.History[0].Step() != `CMD ["nginx"]` || d.History[1].Size != "60MB" {
		t.Errorf("history %+v", d.History)
	}
	if len(d.Containers) != 1 || d.Containers[0].Name != "web" {
		t.Errorf("containers %+v", d.Containers)
	}
	if _, err := ParseDockerImage([]byte("Error: No such image\n")); err == nil {
		t.Error("output without the inspect read")
	}
}
