package session

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// shRunner runs a script with sh on this computer, as a target's runner
// does: the script on standard input, the args its $1 …
type shRunner struct{}

func (shRunner) Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "sh", "-s", "--")
	cmd.Args = append(cmd.Args, args...)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}

func (shRunner) Same(o Runner) bool { _, ok := o.(shRunner); return ok }

// TestComposeListScript runs the compose list script on a fake docker
// and reads the projects it prints.
func TestComposeListScript(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
compose) echo '[{"Name":"shop","Status":"running(2)","ConfigFiles":"/srv/shop/docker-compose.yml,/srv/shop/override.yml"},
{"Name":"blog","Status":"exited(1)","ConfigFiles":"/srv/blog/compose.yaml"}]';;
esac`)
	cmd := exec.Command("sh", "-c", composeListScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	projects, err := ParseComposeList(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 || projects[0].Name != "shop" {
		t.Fatalf("%+v", projects)
	}
	if got := projects[0].ConfigFiles; !slices.Equal(got, []string{"/srv/shop/docker-compose.yml", "/srv/shop/override.yml"}) {
		t.Errorf("config files %q", got)
	}
	if got := projects[1].ConfigFiles; !slices.Equal(got, []string{"/srv/blog/compose.yaml"}) {
		t.Errorf("config files %q", got)
	}
}

// TestComposeListUnsupported: a server whose compose cannot list the
// projects as JSON has none, and says so; one without compose at all
// answers the same way, its projects being known from the containers.
func TestComposeListUnsupported(t *testing.T) {
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
compose) echo "NAME STATUS CONFIG FILES"; echo "shop running(2) /srv/shop/docker-compose.yml"; exit 1;;
esac`)
	cmd := exec.Command("sh", "-c", composeListScript)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := ParseComposeList(out); err != ErrComposeListUnsupported {
		t.Errorf("a table of projects: %v", err)
	}
	for _, out := range []string{"", "@P\n", "@P\nnull\n"} {
		if projects, err := ParseComposeList([]byte(out)); err != nil || len(projects) != 0 {
			t.Errorf("%q: %+v, %v", out, projects, err)
		}
	}
	if _, err := ParseComposeList([]byte("@P\n[not json\n")); err != ErrComposeListUnsupported {
		t.Errorf("broken JSON: %v", err)
	}
}

// TestComposeGroups: the projects `docker compose ls` listed take the
// containers of their label, a project it did not list is known from its
// containers alone, and each project counts the containers that run.
func TestComposeGroups(t *testing.T) {
	containers := []Container{
		{ID: "1", Name: "shop-web-1", State: "running", Labels: "com.docker.compose.project=shop,com.docker.compose.service=web,com.docker.compose.project.config_files=/srv/shop/docker-compose.yml,/srv/shop/override.yml"},
		{ID: "2", Name: "shop-db-1", State: "exited", Labels: "com.docker.compose.project=shop,com.docker.compose.service=db,com.docker.compose.project.config_files=/srv/shop/docker-compose.yml,/srv/shop/override.yml"},
		{ID: "3", Name: "blog-web-1", State: "running", Labels: "com.docker.compose.project=blog,com.docker.compose.service=web,com.docker.compose.project.config_files=/srv/blog/compose.yaml"},
		{ID: "4", Name: "lonely", State: "running", Labels: "com.example.team=ops"},
	}
	groups := ComposeGroups([]ComposeProject{{Name: "shop"}}, containers)
	if len(groups) != 2 {
		t.Fatalf("%+v", groups)
	}
	blog, shop := groups[0], groups[1]
	if blog.Name != "blog" || len(blog.Containers) != 1 || blog.Running() != 1 {
		t.Errorf("blog %+v", blog)
	}
	if got := blog.ConfigFiles; !slices.Equal(got, []string{"/srv/blog/compose.yaml"}) {
		t.Errorf("blog config files %q", got)
	}
	if shop.Name != "shop" || len(shop.Containers) != 2 || shop.Running() != 1 {
		t.Errorf("shop %+v", shop)
	}
	// The running container comes first, whatever order docker listed
	// them in.
	if ids := []string{shop.Containers[0].ID, shop.Containers[1].ID}; !slices.Equal(ids, []string{"1", "2"}) {
		t.Errorf("shop containers %q", ids)
	}
	if got := shop.ConfigFiles; !slices.Equal(got, []string{"/srv/shop/docker-compose.yml", "/srv/shop/override.yml"}) {
		t.Errorf("shop config files %q", got)
	}
	// A project compose listed without its files takes them from its
	// containers.
	groups = ComposeGroups([]ComposeProject{{Name: "shop"}}, containers[:2])
	if got := groups[0].ConfigFiles; !slices.Equal(got, []string{"/srv/shop/docker-compose.yml", "/srv/shop/override.yml"}) {
		t.Errorf("config files from the labels %q", got)
	}
	if got := ComposeGroups(nil, nil); len(got) != 0 {
		t.Errorf("no projects, no containers: %+v", got)
	}
}

// TestComposeLabels: a label's value ends where the next label's name
// begins, so a value holding commas stays whole.
func TestComposeLabels(t *testing.T) {
	c := Container{Labels: "com.docker.compose.project=shop,com.docker.compose.project.config_files=/srv/a.yml,/srv/b.yml,com.docker.compose.service=web,maintainer=ops"}
	if c.ComposeProject() != "shop" || c.ComposeService() != "web" || c.Label("maintainer") != "ops" {
		t.Errorf("%q %q %q", c.ComposeProject(), c.ComposeService(), c.Label("maintainer"))
	}
	if got := c.ComposeConfigFiles(); !slices.Equal(got, []string{"/srv/a.yml", "/srv/b.yml"}) {
		t.Errorf("config files %q", got)
	}
	if c.Label("missing") != "" || (Container{}).ComposeProject() != "" {
		t.Error("a label it does not have read as something")
	}
}

// TestComposeCommand: the script runs compose on the project named, with
// each of its files behind its own -f.
func TestComposeCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	env := fakeDocker(t, `case "$1" in
version) echo 27.1.0;;
compose) shift; echo "compose $*";;
esac`)
	script := ComposeCommand(ComposeUp, "shop", []string{"/srv/shop/docker-compose.yml", "/srv/shop/override.yml"})
	if script == "" {
		t.Fatal("no script")
	}
	cmd := exec.Command("sh", "-c", script, "_", "shop", "/srv/shop/docker-compose.yml", "/srv/shop/override.yml")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := "compose -p shop -f /srv/shop/docker-compose.yml -f /srv/shop/override.yml up -d"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("%q, want %q", got, want)
	}
	// A project with no file of its own is still named.
	cmd = exec.Command("sh", "-c", ComposeCommand(ComposeDown, "shop", nil), "_", "shop")
	cmd.Env = env
	out, err = cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "compose -p shop down" {
		t.Errorf("%q", got)
	}
	for _, bad := range []string{"", "shop; rm -rf /", "$(id)", "a b", "-p", "Shop", "'x'"} {
		if ComposeCommand(ComposeStop, bad, nil) != "" {
			t.Errorf("project %q let through", bad)
		}
	}
	for _, bad := range []string{"", "/srv/a\nb.yml", "/srv/a\x00b.yml"} {
		if ComposeCommand(ComposeStop, "shop", []string{bad}) != "" {
			t.Errorf("file %q let through", bad)
		}
	}
	if ComposeCommand("config", "shop", nil) != "" {
		t.Error("an unknown action let through")
	}
	if err := ComposeDo(context.Background(), shRunner{}, ComposeUp, "bad name", nil); err == nil {
		t.Error("a bad project name ran")
	}
}

// TestComposeFileContent reads a compose file, and no more of a long one
// than it shows; a file it cannot read says why.
func TestComposeFileContent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	short := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(short, []byte("services:\n  web:\n    image: nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	text, truncated, err := ComposeFileContent(context.Background(), shRunner{}, short)
	if err != nil || truncated || !strings.Contains(text, "image: nginx") {
		t.Errorf("%q, %v, %v", text, truncated, err)
	}
	long := filepath.Join(dir, "long.yml")
	if err := os.WriteFile(long, []byte(strings.Repeat("a", composeFileMax+100)), 0o644); err != nil {
		t.Fatal(err)
	}
	text, truncated, err = ComposeFileContent(context.Background(), shRunner{}, long)
	if err != nil || !truncated || len(text) != composeFileMax {
		t.Errorf("%d bytes, %v, %v", len(text), truncated, err)
	}
	if _, _, err := ComposeFileContent(context.Background(), shRunner{}, filepath.Join(dir, "missing.yml")); err == nil {
		t.Error("a file that is not there was read")
	}
	if _, _, err := ComposeFileContent(context.Background(), shRunner{}, "a\nb.yml"); err == nil {
		t.Error("a path with a control character was read")
	}
}
