package session

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Compose projects: what `docker compose ls` lists, the containers that
// carry a project's label, what can be done to a project and the
// configuration files it names.

// ErrComposeListUnsupported is a compose that cannot list the projects as
// JSON, or a server without a compose plugin at all: what projects there
// are is then known from the labels of the containers (ComposeGroups).
var ErrComposeListUnsupported = errors.New("session: this docker compose cannot list projects")

// composeListScript prints the compose projects of the server (after
// @P), as `docker compose ls` writes them. It ends well whatever compose
// says: a server whose compose cannot list them has none here, and its
// containers' labels say what there are.
const composeListScript = dockerPrelude + `echo @P
$D compose ls -a --format json 2>/dev/null
exit 0`

// ComposeProject is one compose project of a server: what `docker compose
// ls` said of it and the containers that carry its label.
type ComposeProject struct {
	Name string
	// ConfigFiles are the compose files the project was started with.
	ConfigFiles []string
	// Containers are the project's containers, the running ones first.
	Containers []Container
}

// Running is how many of the project's containers run.
func (p ComposeProject) Running() int {
	n := 0
	for _, c := range p.Containers {
		if c.Running() {
			n++
		}
	}
	return n
}

// ComposeProject is the compose project the container belongs to, "" for
// a container of none; ComposeService is its service in that project.
func (c Container) ComposeProject() string { return c.Label("com.docker.compose.project") }

func (c Container) ComposeService() string { return c.Label("com.docker.compose.service") }

// ComposeConfigFiles are the compose files the container's project was
// started with, as the container's own label says.
func (c Container) ComposeConfigFiles() []string {
	return composeFiles(c.Label("com.docker.compose.project.config_files"))
}

// composeListed is a project as `docker compose ls --format json` writes
// it.
type composeListed struct {
	Name        string `json:"Name"`
	ConfigFiles string `json:"ConfigFiles"`
}

// DockerComposeList reads the compose projects of a target, as `docker
// compose ls` lists them.
func DockerComposeList(ctx context.Context, r Runner) ([]ComposeProject, error) {
	out, err := runDocker(ctx, r, composeListScript)
	if err != nil {
		return nil, err
	}
	return ParseComposeList(out)
}

// ParseComposeList reads the output of the compose list script:
// ErrComposeListUnsupported for a compose that printed no JSON.
func ParseComposeList(out []byte) ([]ComposeProject, error) {
	parts, _ := dockerSections(out, "@P")
	text := strings.TrimSpace(parts["@P"])
	if text == "" || text == "null" {
		return nil, nil
	}
	var raw []composeListed
	if !strings.HasPrefix(text, "[") || json.Unmarshal([]byte(text), &raw) != nil {
		return nil, ErrComposeListUnsupported
	}
	projects := make([]ComposeProject, 0, len(raw))
	for _, p := range raw {
		if p.Name != "" {
			projects = append(projects, ComposeProject{Name: p.Name, ConfigFiles: composeFiles(p.ConfigFiles)})
		}
	}
	return projects, nil
}

// composeFiles are the paths of a comma separated list of compose files.
func composeFiles(list string) []string {
	var out []string
	for _, f := range strings.Split(list, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// ComposeGroups joins the projects `docker compose ls` listed with the
// containers that carry a compose project's label, so that each project
// has its containers: those of a project it listed, and, for a project it
// did not (a server whose compose cannot list them), those of its label
// alone. The projects come sorted by name.
func ComposeGroups(projects []ComposeProject, containers []Container) []ComposeProject {
	byProject := map[string][]Container{}
	for _, c := range containers {
		if p := c.ComposeProject(); p != "" {
			byProject[p] = append(byProject[p], c)
		}
	}
	out := make([]ComposeProject, 0, len(projects)+len(byProject))
	seen := make(map[string]bool, len(projects))
	for _, p := range projects {
		if seen[p.Name] {
			continue
		}
		seen[p.Name] = true
		p.Containers = sortComposeContainers(byProject[p.Name])
		if len(p.ConfigFiles) == 0 {
			p.ConfigFiles = composeFilesOf(p.Containers)
		}
		out = append(out, p)
	}
	for name, cs := range byProject {
		if !seen[name] {
			out = append(out, ComposeProject{Name: name, Containers: sortComposeContainers(cs), ConfigFiles: composeFilesOf(cs)})
		}
	}
	slices.SortFunc(out, func(a, b ComposeProject) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// composeFilesOf are the compose files the containers say their project
// was started with, those of the first that says.
func composeFilesOf(cs []Container) []string {
	for _, c := range cs {
		if fs := c.ComposeConfigFiles(); len(fs) > 0 {
			return fs
		}
	}
	return nil
}

// sortComposeContainers orders a project's containers: the running ones
// first, then by service and by name.
func sortComposeContainers(cs []Container) []Container {
	slices.SortStableFunc(cs, func(a, b Container) int {
		if a.Running() != b.Running() {
			if a.Running() {
				return -1
			}
			return 1
		}
		if n := strings.Compare(a.ComposeService(), b.ComposeService()); n != 0 {
			return n
		}
		return strings.Compare(a.Name, b.Name)
	})
	return cs
}

// ComposeAction is what can be done to a compose project.
type ComposeAction string

const (
	ComposeUp      ComposeAction = "up -d"
	ComposeStop    ComposeAction = "stop"
	ComposeRestart ComposeAction = "restart"
	ComposeDown    ComposeAction = "down"
)

func composeActionOK(a ComposeAction) bool {
	switch a {
	case ComposeUp, ComposeStop, ComposeRestart, ComposeDown:
		return true
	}
	return false
}

// composeName is a compose project name docker may be given: lower-case
// letters, digits, dashes and underscores, never shell syntax or a flag.
var composeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// composeNameOK reports whether name may go into a compose command.
func composeNameOK(name string) bool { return composeName.MatchString(name) }

// composePathOK reports whether path may be given to compose as a file:
// a path with no control characters in it. It follows its own flag or
// "--", so what it starts with says nothing.
func composePathOK(path string) bool {
	if path == "" || len(path) > 4096 {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// composeScript runs `docker compose -p "$1" -f … <verb>`: the project
// is $1 and the compose files are the arguments after it, each of which
// is moved to the end behind its own -f, so that compose has the
// project's own configuration whatever it would find on its own.
const composeScript = `name=$1
shift
n=$#
while [ "$n" -gt 0 ]; do
  f=$1
  shift
  set -- "$@" -f "$f"
  n=$((n - 1))
done
$D compose -p "$name" "$@" `

// ComposeCommand is the script doing action to the project $1, started
// from the compose files $2 …, "" for an action, a name or a path that
// may not be.
func ComposeCommand(action ComposeAction, name string, files []string) string {
	if !composeActionOK(action) || !composeNameOK(name) {
		return ""
	}
	for _, f := range files {
		if !composePathOK(f) {
			return ""
		}
	}
	return dockerPrelude + composeScript + string(action)
}

// ComposeDo does action to the compose project name, started from the
// compose files.
func ComposeDo(ctx context.Context, r Runner, action ComposeAction, name string, files []string) error {
	script := ComposeCommand(action, name, files)
	if script == "" {
		return errors.New("session: bad compose project")
	}
	_, err := runDocker(ctx, r, script, append([]string{name}, files...)...)
	return err
}

// composeFileMax is how much of a compose file is read.
const composeFileMax = 256 << 10

// ComposeFile is a configuration file of a compose project, as read on
// the server.
type ComposeFile struct {
	Path string
	Text string
	// Truncated is set when the file is longer than what Text holds.
	Truncated bool
	// Err is why the file could not be read, "" when it was.
	Err string
}

// ComposeFileContent reads the first composeFileMax bytes of the file
// path; truncated says whether there was more of it.
func ComposeFileContent(ctx context.Context, r Runner, path string) (text string, truncated bool, err error) {
	if !composePathOK(path) {
		return "", false, errors.New("session: bad compose file path")
	}
	out, _, err := runScript(ctx, r, `head -c `+strconv.Itoa(composeFileMax+1)+` -- "$1"`, path)
	if err != nil {
		return "", false, err
	}
	if len(out) > composeFileMax {
		out, truncated = out[:composeFileMax], true
	}
	return strings.ToValidUTF8(string(out), ""), truncated, nil
}
