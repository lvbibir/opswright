package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrNoDocker is a server without the docker command; ErrDockerDenied one
// whose daemon the user may not reach (not in the docker group, and no
// sudo without a password).
var (
	ErrNoDocker     = errors.New("session: docker is not installed")
	ErrDockerDenied = errors.New("session: no permission to use docker")
)

// dockerPrelude finds docker, and runs it as the user or, when the
// daemon refuses the user, through sudo where that asks no password: $D
// is then the command. It exits 127 without docker and 77 without the
// right to use it.
const dockerPrelude = `command -v docker >/dev/null 2>&1 || exit 127
D=docker
if ! docker version --format "{{.Server.Version}}" >/dev/null 2>&1; then
  if sudo -n docker version --format "{{.Server.Version}}" >/dev/null 2>&1; then D="sudo -n docker"; else
    docker version --format "{{.Server.Version}}" 2>&1 | grep -qi "permission denied" && exit 77
  fi
fi
`

// dockerListScript prints the containers (after @C) and the images
// (after @I), one JSON object a line, the daemon's version (@V) and the
// command docker runs as (@D).
const dockerListScript = dockerPrelude + `echo "@V $($D version --format "{{.Server.Version}}" 2>/dev/null)"
echo "@D $D"
echo @C
$D ps -a --no-trunc --format "{{json .}}" || exit 1
echo @I
$D images --format "{{json .}}" || exit 1`

// Container is a Docker container as docker ps lists it.
type Container struct {
	ID      string `json:"ID"`
	Name    string `json:"Names"`
	Image   string `json:"Image"`
	Command string `json:"Command"`
	// State is the state docker ps printed, or, for a CLI that prints
	// none of its own, what its Status says: running, paused, restarting,
	// created, exited, dead or removing.
	State   string `json:"State"`
	Status  string `json:"Status"`
	Ports   string `json:"Ports"`
	Created string `json:"RunningFor"`
	// Labels is the container's labels as docker ps joins them:
	// "key=value" pairs separated by commas.
	Labels string `json:"Labels"`
}

// labelRe finds where each label of a docker ps Labels line begins: a
// name and its "=", at the start of the line or after a comma. A value
// holding commas of its own (the config files of a compose project) ends
// where the next label's name begins.
var labelRe = regexp.MustCompile(`(?:^|,)([A-Za-z0-9][A-Za-z0-9_.-]*)=`)

// Label is the value of the container's label name, "" when it has none.
func (c Container) Label(name string) string {
	ms := labelRe.FindAllStringSubmatchIndex(c.Labels, -1)
	for i, m := range ms {
		if c.Labels[m[2]:m[3]] != name {
			continue
		}
		end := len(c.Labels)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		return strings.TrimSpace(c.Labels[m[1]:end])
	}
	return ""
}

// Running reports whether the container runs (paused or not).
func (c Container) Running() bool {
	return c.State == "running" || c.State == "paused" || c.State == "restarting"
}

// containerStates are the states docker ps prints in a container's State.
var containerStates = []string{"running", "paused", "restarting", "created", "exited", "dead", "removing"}

// stateOf is the container's state as the panel shows it. A state docker
// printed in State stands; where it prints none — docker 19.03 and older
// leave State out of {{json .}} — the Status says it instead ("Up 5 days
// (healthy)", "Up 2 hours (Paused)", "Restarting (1) 5 seconds ago",
// "Exited (0) 1 day ago"). A State that is none of docker's own, and a
// Status that says nothing of it, are left as they are.
func (c Container) stateOf() string {
	if slices.Contains(containerStates, c.State) {
		return c.State
	}
	s := strings.ToLower(strings.TrimSpace(c.Status))
	switch {
	case strings.HasPrefix(s, "restarting"):
		return "restarting"
	case strings.Contains(s, "(paused)"):
		return "paused"
	case strings.HasPrefix(s, "up "):
		return "running"
	case strings.HasPrefix(s, "exited"):
		return "exited"
	case strings.HasPrefix(s, "created"):
		return "created"
	case strings.HasPrefix(s, "dead"):
		return "dead"
	}
	return c.State
}

// parseContainer reads one line of docker ps: the container it lists, and
// whether it is one at all.
func parseContainer(line []byte) (Container, bool) {
	var c Container
	if json.Unmarshal(line, &c) != nil || c.ID == "" {
		return Container{}, false
	}
	c.State = c.stateOf()
	return c, true
}

// Image is a Docker image as docker images lists it.
type Image struct {
	ID         string `json:"ID"`
	Repository string `json:"Repository"`
	Tag        string `json:"Tag"`
	Size       string `json:"Size"`
	Created    string `json:"CreatedSince"`
}

// Ref is the image as docker names it: repository:tag, or its ID when it
// has neither.
func (i Image) Ref() string {
	if i.Repository == "" || i.Repository == "<none>" {
		return i.ID
	}
	if i.Tag == "" || i.Tag == "<none>" {
		return i.Repository
	}
	return i.Repository + ":" + i.Tag
}

// DockerInfo is what DockerList read. Sudo is set when the user reaches
// the daemon only through sudo.
type DockerInfo struct {
	Version    string
	Sudo       bool
	Containers []Container
	Images     []Image
}

// ParseDockerList reads the output of the list script.
func ParseDockerList(out []byte) (DockerInfo, error) {
	var d DockerInfo
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	part := ""
	seen := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "@V"):
			d.Version = strings.TrimSpace(strings.TrimPrefix(line, "@V"))
		case strings.HasPrefix(line, "@D"):
			d.Sudo = strings.Contains(line, "sudo")
		case line == "@C" || line == "@I":
			part, seen = line, true
		case line == "" || !strings.HasPrefix(line, "{"):
		case part == "@C":
			if c, ok := parseContainer([]byte(line)); ok {
				d.Containers = append(d.Containers, c)
			}
		case part == "@I":
			var i Image
			if json.Unmarshal([]byte(line), &i) == nil && i.ID != "" {
				d.Images = append(d.Images, i)
			}
		}
	}
	if !seen {
		return DockerInfo{}, errors.New("session: unreadable docker output")
	}
	return d, nil
}

// Network is a Docker network as docker network ls lists it. Subnet is
// what its IPAM hands out, which the listing does not print: it is
// filled from docker network inspect, and empty when that says nothing.
type Network struct {
	ID     string `json:"ID"`
	Name   string `json:"Name"`
	Driver string `json:"Driver"`
	Scope  string `json:"Scope"`
	Subnet string
}

// Volume is a Docker volume as docker volume ls lists it.
type Volume struct {
	Name       string `json:"Name"`
	Driver     string `json:"Driver"`
	Mountpoint string `json:"Mountpoint"`
	Scope      string `json:"Scope"`
}

// DockerResources is what DockerResourceList read.
type DockerResources struct {
	Networks []Network
	Volumes  []Volume
}

// dockerResourceScript prints the networks (@N, one JSON object a line)
// and the volumes (@V, one JSON object a line) of the server, and the
// address ranges the networks hand out (@S, a network's name and its
// subnets), which the listing does not print. It is a command of its
// own, and not a part of the list script: a server whose networks or
// volumes cannot be listed still lists its containers and its images.
// The subnets are a second command, which may fail on its own: the
// networks stand without them. It reads them by name, which the listing
// and the inspect agree on.
const dockerResourceScript = dockerPrelude + `echo @N
$D network ls --format "{{json .}}" || exit 1
echo @S
$D network inspect --format "{{.Name}} {{range .IPAM.Config}}{{.Subnet}} {{end}}" $($D network ls -q 2>/dev/null) 2>/dev/null
echo @V
$D volume ls --format "{{json .}}" || exit 1`

// ParseDockerResources reads the output of the resource script.
func ParseDockerResources(out []byte) (DockerResources, error) {
	var d DockerResources
	parts, ok := dockerSections(out, "@N", "@S", "@V")
	if !ok {
		return d, errors.New("session: unreadable docker output")
	}
	subnets := map[string]string{}
	for line := range strings.Lines(parts["@S"]) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		subnets[fields[0]] = strings.Join(fields[1:], ", ")
	}
	for line := range strings.Lines(parts["@N"]) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var n Network
		if json.Unmarshal([]byte(line), &n) == nil && n.ID != "" {
			n.Subnet = subnets[n.Name]
			d.Networks = append(d.Networks, n)
		}
	}
	for line := range strings.Lines(parts["@V"]) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var v Volume
		if json.Unmarshal([]byte(line), &v) == nil && v.Name != "" {
			d.Volumes = append(d.Volumes, v)
		}
	}
	return d, nil
}

// DockerResourceList reads the networks and the volumes of a target.
func DockerResourceList(ctx context.Context, r Runner) (DockerResources, error) {
	out, err := runDocker(ctx, r, dockerResourceScript)
	if err != nil {
		return DockerResources{}, err
	}
	return ParseDockerResources(out)
}

// runDocker runs script under sh, args its $1 …, its stdout returned and
// its stderr in the error of a failure. The args are checked references
// (DockerRefOK), which hold no quote.
func runDocker(ctx context.Context, r Runner, script string, args ...string) ([]byte, error) {
	out, code, err := runScript(ctx, r, script, args...)
	switch code {
	case 127:
		return nil, ErrNoDocker
	case 77:
		return nil, ErrDockerDenied
	}
	return out, err
}

// runScript runs script under sh, args its $1 …: its stdout, its exit
// status (-1 when it has none) and the error of a failure. A command that
// ran and failed says why in its own words, from its stderr; one that
// never ran leaves the error for the caller to read.
func runScript(ctx context.Context, r Runner, script string, args ...string) ([]byte, int, error) {
	var out, errb bytes.Buffer
	err := r.Run(ctx, script, args, &out, &errb)
	code := ExitStatus(err)
	if code >= 0 {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return nil, code, errors.New(lastLine(msg))
		}
	}
	return out.Bytes(), code, err
}

func lastLine(s string) string {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

// DockerList reads the containers and the images of a target.
func DockerList(ctx context.Context, r Runner) (DockerInfo, error) {
	out, err := runDocker(ctx, r, dockerListScript)
	if err != nil {
		return DockerInfo{}, err
	}
	return ParseDockerList(out)
}

// DockerAction is what can be done to a container or an image.
type DockerAction string

const (
	DockerStart       DockerAction = "start"
	DockerStop        DockerAction = "stop"
	DockerRestart     DockerAction = "restart"
	DockerPause       DockerAction = "pause"
	DockerUnpause     DockerAction = "unpause"
	DockerRemove      DockerAction = "rm -f"
	DockerRemoveImage DockerAction = "rmi"
)

// dockerRef is a container or image reference docker may be given: IDs,
// names and repository:tag@digest refs, never shell syntax.
var dockerRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/@+-]*$`)

// DockerRefOK reports whether ref may go into a docker command.
func DockerRefOK(ref string) bool { return len(ref) <= 512 && dockerRef.MatchString(ref) }

func dockerActionOK(a DockerAction) bool {
	switch a {
	case DockerStart, DockerStop, DockerRestart, DockerPause, DockerUnpause, DockerRemove, DockerRemoveImage:
		return true
	}
	return false
}

// DockerCommand is the script doing action to ref, "" for an action or a
// reference that may not be.
func DockerCommand(action DockerAction, ref string) string {
	if !dockerActionOK(action) || !DockerRefOK(ref) {
		return ""
	}
	return dockerPrelude + `$D ` + string(action) + ` "$1"`
}

// DockerDo does action to the container or image ref.
func DockerDo(ctx context.Context, r Runner, action DockerAction, ref string) error {
	script := DockerCommand(action, ref)
	if script == "" {
		return errors.New("session: bad docker reference")
	}
	_, err := runDocker(ctx, r, script, ref)
	return err
}

// DockerLogs is the last lines of a container's output, stdout and
// stderr together.
func DockerLogs(ctx context.Context, r Runner, ref string, lines int) (string, error) {
	if !DockerRefOK(ref) {
		return "", errors.New("session: bad docker reference")
	}
	if lines <= 0 || lines > 5000 {
		lines = 500
	}
	out, err := runDocker(ctx, r, dockerPrelude+`$D logs --tail `+strconv.Itoa(lines)+` "$1" 2>&1`, ref)
	return string(out), err
}

// dockerDetailScript prints what docker inspect says of the container $1
// (after @J), and, while it runs, its resource use (@S, one JSON object)
// and its processes (@T, as docker top prints them).
const dockerDetailScript = dockerPrelude + `echo @J
$D inspect --type container "$1" || exit 1
[ "$($D inspect --type container --format "{{.State.Running}}" "$1" 2>/dev/null)" = true ] || exit 0
echo @S
$D stats --no-stream --no-trunc --format "{{json .}}" "$1" 2>/dev/null
echo @T
$D top "$1" -eo pid,user,pcpu,pmem,etime,args 2>/dev/null || $D top "$1" 2>/dev/null
exit 0`

// ContainerStats is a running container's resource use, as docker stats
// words it, and the memory it was given.
type ContainerStats struct {
	ID       string `json:"ID"`
	CPU      string `json:"CPUPerc"`
	Mem      string `json:"MemPerc"`
	MemUsage string `json:"MemUsage"`
	NetIO    string `json:"NetIO"`
	BlockIO  string `json:"BlockIO"`
	PIDs     string `json:"PIDs"`
	// MemLimit is the memory the container was given, in bytes, 0 when it
	// has no limit of its own: docker stats then shows the host's memory
	// as its limit.
	MemLimit int64
}

// Percent is a docker stats percentage ("12.5%") as a number, -1 when
// it holds none.
func Percent(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%")), 64)
	if err != nil {
		return -1
	}
	return f
}

// dockerStatsScript prints the resource use of the running containers
// (@S, one JSON object a line) and the memory each of them was given
// (@L, its ID and HostConfig.Memory, 0 for none). It is a command of its
// own, and not a part of the list script: docker stats samples every
// container and fails on its own, so a listing must not wait for it.
// Like the list, it asks for the IDs untruncated, so the two agree on
// them. The limits are a second command, which may fail on its own: the
// readings stand without them.
const dockerStatsScript = dockerPrelude + `echo @S
$D stats --no-stream --no-trunc --format "{{json .}}"
echo @L
$D inspect --type container --format "{{.Id}} {{.HostConfig.Memory}}" $($D ps -q) 2>/dev/null
exit 0`

// ParseDockerStats reads the output of the stats script: the readings
// by container ID.
func ParseDockerStats(out []byte) map[string]ContainerStats {
	parts, _ := dockerSections(out, "@S", "@L")
	limits := map[string]int64{}
	for line := range strings.Lines(parts["@L"]) {
		id, limit, ok := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.ParseInt(limit, 10, 64); ok && err == nil {
			limits[id] = n
		}
	}
	stats := map[string]ContainerStats{}
	for line := range strings.Lines(parts["@S"]) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var st ContainerStats
		if json.Unmarshal([]byte(line), &st) == nil && st.ID != "" {
			st.MemLimit = limits[st.ID]
			stats[st.ID] = st
		}
	}
	return stats
}

// DockerStats reads the resource use of the running containers, by
// container ID. A container that does not run has none, and so has a
// server whose docker stats fails: the panel shows no readings rather
// than stale ones.
func DockerStats(ctx context.Context, r Runner) map[string]ContainerStats {
	out, err := runDocker(ctx, r, dockerStatsScript)
	if err != nil {
		return nil
	}
	return ParseDockerStats(out)
}

// Mount is a volume or a bind of a container.
type Mount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
}

// ContainerNet is a network the container is on.
type ContainerNet struct {
	Name    string
	IP      string `json:"IPAddress"`
	IPv6    string `json:"GlobalIPv6Address"`
	Gateway string `json:"Gateway"`
	MAC     string `json:"MacAddress"`
}

// ContainerInspect is the part of docker inspect the details show.
type ContainerInspect struct {
	ID      string   `json:"Id"`
	Name    string   `json:"Name"`
	Created string   `json:"Created"`
	Path    string   `json:"Path"`
	Args    []string `json:"Args"`
	Image   string   `json:"Image"`
	Driver  string   `json:"Driver"`
	Restart int      `json:"RestartCount"`
	State   struct {
		Status     string `json:"Status"`
		Pid        int    `json:"Pid"`
		ExitCode   int    `json:"ExitCode"`
		Error      string `json:"Error"`
		OOMKilled  bool   `json:"OOMKilled"`
		StartedAt  string `json:"StartedAt"`
		FinishedAt string `json:"FinishedAt"`
		Health     *struct {
			Status        string `json:"Status"`
			FailingStreak int    `json:"FailingStreak"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Hostname   string            `json:"Hostname"`
		User       string            `json:"User"`
		Env        []string          `json:"Env"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		WorkingDir string            `json:"WorkingDir"`
		Image      string            `json:"Image"`
		Labels     map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode   string `json:"NetworkMode"`
		Privileged    bool   `json:"Privileged"`
		RestartPolicy struct {
			Name  string `json:"Name"`
			Count int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		Memory   int64 `json:"Memory"`
		NanoCpus int64 `json:"NanoCpus"`
		ShmSize  int64 `json:"ShmSize"`
	} `json:"HostConfig"`
	Mounts          []Mount `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]ContainerNet `json:"Networks"`
	} `json:"NetworkSettings"`
}

// Command is how the container was started: its entrypoint and its
// arguments.
func (c ContainerInspect) Command() string {
	return strings.TrimSpace(strings.Join(append([]string{c.Path}, c.Args...), " "))
}

// Nets are the container's networks, by name.
func (c ContainerInspect) Nets() []ContainerNet {
	ns := make([]ContainerNet, 0, len(c.NetworkSettings.Networks))
	for name, n := range c.NetworkSettings.Networks {
		n.Name = name
		ns = append(ns, n)
	}
	slices.SortFunc(ns, func(a, b ContainerNet) int { return strings.Compare(a.Name, b.Name) })
	return ns
}

// Top is the processes of a container: the columns docker top printed,
// and a row of as many cells for each process.
type Top struct {
	Titles []string
	Rows   [][]string
}

// ContainerDetail is what DockerInspect read: Stats and Top are only
// read while the container runs.
type ContainerDetail struct {
	Inspect ContainerInspect
	Stats   *ContainerStats
	Top     Top
}

// ParseDockerDetail reads the output of the detail script.
func ParseDockerDetail(out []byte) (ContainerDetail, error) {
	var d ContainerDetail
	parts, ok := dockerSections(out, "@J", "@S", "@T")
	if !ok {
		return d, errors.New("session: unreadable docker output")
	}
	var all []ContainerInspect
	if err := json.Unmarshal([]byte(parts["@J"]), &all); err != nil || len(all) == 0 {
		return d, errors.New("session: unreadable docker output")
	}
	d.Inspect = all[0]
	if s := strings.TrimSpace(parts["@S"]); s != "" {
		var st ContainerStats
		if json.Unmarshal([]byte(s), &st) == nil {
			d.Stats = &st
		}
	}
	d.Top = parseTop(parts["@T"])
	return d, nil
}

// dockerSections splits a script's output at the lines that are one of
// marks into what follows each; ok is false when it has none of them.
func dockerSections(out []byte, marks ...string) (parts map[string]string, ok bool) {
	parts = map[string]string{}
	var b strings.Builder
	part := ""
	flush := func() {
		if part != "" {
			parts[part] = b.String()
		}
		b.Reset()
	}
	for line := range strings.Lines(string(out)) {
		if t := strings.TrimSpace(line); slices.Contains(marks, t) {
			flush()
			part = t
			continue
		}
		if part != "" {
			b.WriteString(line)
		}
	}
	flush()
	return parts, part != ""
}

// parseTop reads docker top: a line of titles, then a line a process,
// whose last cell (the command) may hold spaces.
func parseTop(s string) Top {
	var t Top
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if t.Titles == nil {
			t.Titles = f
			continue
		}
		n := len(t.Titles)
		if len(f) > n {
			// The command is what is left after the other cells.
			rest := strings.TrimSpace(line)
			for range n - 1 {
				rest = strings.TrimLeft(rest[strings.IndexFunc(rest, isSpace):], " \t")
			}
			f = append(f[:n-1], strings.TrimSpace(rest))
		}
		t.Rows = append(t.Rows, f)
	}
	return t
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' }

// DockerInspect reads the details of the container ref.
func DockerInspect(ctx context.Context, r Runner, ref string) (ContainerDetail, error) {
	if !DockerRefOK(ref) {
		return ContainerDetail{}, errors.New("session: bad docker reference")
	}
	out, err := runDocker(ctx, r, dockerDetailScript, ref)
	if err != nil {
		return ContainerDetail{}, err
	}
	return ParseDockerDetail(out)
}

// dockerImageScript prints what docker image inspect says of the image
// $1 (after @J), its layers as docker history lists them (@H, one JSON
// object a line) and the containers made from it (@C, as docker ps).
const dockerImageScript = dockerPrelude + `echo @J
$D image inspect "$1" || exit 1
echo @H
$D history --no-trunc --format "{{json .}}" "$1" 2>/dev/null
echo @C
$D ps -a --no-trunc --filter "ancestor=$1" --format "{{json .}}" 2>/dev/null
exit 0`

// ImageInspect is the part of docker image inspect the details show.
type ImageInspect struct {
	ID            string   `json:"Id"`
	RepoTags      []string `json:"RepoTags"`
	RepoDigests   []string `json:"RepoDigests"`
	Created       string   `json:"Created"`
	Author        string   `json:"Author"`
	DockerVersion string   `json:"DockerVersion"`
	Architecture  string   `json:"Architecture"`
	Variant       string   `json:"Variant"`
	Os            string   `json:"Os"`
	Size          int64    `json:"Size"`
	Config        struct {
		User         string              `json:"User"`
		Env          []string            `json:"Env"`
		Cmd          []string            `json:"Cmd"`
		Entrypoint   []string            `json:"Entrypoint"`
		WorkingDir   string              `json:"WorkingDir"`
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
		Volumes      map[string]struct{} `json:"Volumes"`
		Labels       map[string]string   `json:"Labels"`
	} `json:"Config"`
	RootFS struct {
		Layers []string `json:"Layers"`
	} `json:"RootFS"`
}

// Platform is the image's OS and architecture, as linux/arm64/v8.
func (i ImageInspect) Platform() string {
	return strings.Join(slices.DeleteFunc([]string{i.Os, i.Architecture, i.Variant}, func(s string) bool { return s == "" }), "/")
}

// ImageLayer is a step of an image's build, as docker history lists it.
type ImageLayer struct {
	ID        string `json:"ID"`
	CreatedBy string `json:"CreatedBy"`
	Created   string `json:"CreatedSince"`
	Size      string `json:"Size"`
	Comment   string `json:"Comment"`
}

// Step is the instruction that made the layer, without the shell the
// legacy builder wrapped it in.
func (l ImageLayer) Step() string {
	s := strings.TrimSpace(l.CreatedBy)
	s = strings.TrimPrefix(s, "/bin/sh -c #(nop) ")
	return strings.TrimSpace(s)
}

// ImageDetail is what DockerImageInspect read.
type ImageDetail struct {
	Inspect    ImageInspect
	History    []ImageLayer
	Containers []Container
}

// ParseDockerImage reads the output of the image script.
func ParseDockerImage(out []byte) (ImageDetail, error) {
	var d ImageDetail
	parts, ok := dockerSections(out, "@J", "@H", "@C")
	if !ok {
		return d, errors.New("session: unreadable docker output")
	}
	var all []ImageInspect
	if err := json.Unmarshal([]byte(parts["@J"]), &all); err != nil || len(all) == 0 {
		return d, errors.New("session: unreadable docker output")
	}
	d.Inspect = all[0]
	for line := range strings.Lines(parts["@H"]) {
		var l ImageLayer
		if json.Unmarshal([]byte(line), &l) == nil && (l.CreatedBy != "" || l.ID != "") {
			d.History = append(d.History, l)
		}
	}
	for line := range strings.Lines(parts["@C"]) {
		if c, ok := parseContainer([]byte(line)); ok {
			d.Containers = append(d.Containers, c)
		}
	}
	return d, nil
}

// DockerImageInspect reads the details of the image ref.
func DockerImageInspect(ctx context.Context, r Runner, ref string) (ImageDetail, error) {
	if !DockerRefOK(ref) {
		return ImageDetail{}, errors.New("session: bad docker reference")
	}
	out, err := runDocker(ctx, r, dockerImageScript, ref)
	if err != nil {
		return ImageDetail{}, err
	}
	return ParseDockerImage(out)
}
