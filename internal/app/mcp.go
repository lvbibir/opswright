package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lvbibir/opswright/internal/ai/audit"
	"github.com/lvbibir/opswright/internal/ai/policy"
	"github.com/lvbibir/opswright/internal/ai/remote"
	"github.com/lvbibir/opswright/internal/ai/tool"
	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/mcp"
	"github.com/lvbibir/opswright/internal/session"
	"golang.org/x/crypto/ssh"
)

// mcpState is the agents' server (open API, MCP and skill) and the SSH
// connections agents opened through it. srv, err, token and skill belong
// to the UI thread; the sessions, which the tools change on the server's
// goroutines, are under mu.
type mcpState struct {
	srv   *mcp.Server
	err   error
	token string
	// skill is the SKILL.md served and installed, for this token and port.
	skill    string
	skillErr error
	// skillMark identifies what an installed skill should hold for the
	// current endpoint and token. It is kept while agent access is off,
	// so a skill installed for another port or token reads as stale
	// rather than current.
	skillMark string

	mu         sync.Mutex
	sessions   []*mcpSession
	next       int
	pending    int
	generation uint64
	life       context.Context
	cancel     context.CancelFunc
	work       sync.WaitGroup
}

// mcpSession is one connection an agent opened with connect. It holds a
// reference on the host's pooled connection until it is closed.
type mcpSession struct {
	id     string
	host   assets.Host
	client *ssh.Client
	// execOK is whether commands run over the exec channel. It is false
	// for a gateway that routes and refuses it (a bastion that serves
	// only a shell), whose commands go over shell instead.
	execOK bool
	// elevate is the session's elevation ("off", "auto" or "on"), as
	// connect set it. "on" runs every command as root; "auto" runs as
	// the login user and retries a denied command as root only when the
	// rules grade it read-only; "off" never elevates.
	elevate string
	shell   *mcpShell
	// root is the session's shell made root, opened on the first command
	// that asks for root (as_root, or an "on"/"auto" session).
	root    *mcpShell
	release func()
	since   time.Time
	life    *mcpSessionLife
}

// mcpShell is a session's private shell for a gateway that refuses the
// exec channel: dialed on the first command and kept for the next, with
// mu serializing runs, since a shell takes one command at a time. A
// session reads it through a pointer, so it is never copied.
type mcpShell struct {
	mu      sync.Mutex
	run     commandRunner
	release func()
}

// The session owns command cancellation, never the shared SSH transport.
type mcpSessionLife struct {
	ctx    context.Context
	cancel context.CancelFunc
	runs   sync.WaitGroup
	done   chan struct{}
}

func (s *mcpSession) close(done func()) {
	s.life.cancel()
	// Remote cancellation may wait for process cleanup; never block the UI thread.
	go func() {
		defer done()
		defer close(s.life.done)
		s.life.runs.Wait()
		// runs.Wait orders the first command's shell dial before this read.
		if s.shell != nil && s.shell.release != nil {
			s.shell.release()
		}
		if s.root != nil && s.root.release != nil {
			s.root.release()
		}
		s.release()
	}()
}

// mcpAsk is the risk notice shown before the endpoint is turned on. at
// is when it first showed; confirming waits mcpWait from then.
type mcpAsk struct {
	open bool
	at   time.Time
}

const (
	// mcpWait is how long the risk notice shows before it can be confirmed.
	mcpWait = 3 * time.Second
	// mcpMaxSessions bounds the connections agents hold at once.
	mcpMaxSessions = 16
	// mcpTimeout is a command's limit unless the agent asks for another,
	// within remote's bounds.
	mcpTimeout = remote.DefaultCommandTimeout
	// mcpMode is the permission mode an agent's command is recorded under:
	// the request never went through a policy mode.
	mcpMode = "mcp"
)

// errMCPNeedsInput refuses a host that logs in with something the user
// types: the endpoint never asks for a secret, nor hands one out.
var errMCPNeedsInput = errors.New("this host needs a password or passphrase typed in Opswright; MCP never asks for secrets, so the connection was refused")

// syncMCP starts or stops the endpoint as the settings say, on the
// settings' address and port. Restarting drops every agent connection.
func (a *App) syncMCP() {
	a.stopMCP()
	if !a.unlocked() {
		return
	}
	tok, err := a.mcpToken()
	if err == nil {
		base := mcp.Base(a.settings.MCPHost, a.settings.MCPPort)
		// The marker is what an installed skill is compared against, so it
		// is kept even while agent access is off.
		a.mcp.skillMark = skillMarker(base, tok)
		if a.settings.MCPEnabled {
			h := a.mcpHandler(tok)
			skill := skillText(base, tok, tool.For(tool.AgentAPI))
			h.Skill = func() string { return skill }
			a.mcp.token, a.mcp.skill = tok, skill
			a.mcp.srv, err = mcp.Listen(a.settings.MCPHost, a.settings.MCPPort, h)
		}
	}
	// With agent access off, stopMCP already cleared it: a token error
	// must not report a failed stop.
	if a.settings.MCPEnabled {
		a.mcp.err = err
	}
	if a.mcp.srv != nil {
		a.mcp.skillErr = a.refreshSkills()
	}
}

// stopMCP closes the endpoint, which cancels the commands running, and
// the agents' connections.
func (a *App) stopMCP() {
	if a.mcp.srv != nil {
		a.mcp.srv.Close()
		a.mcp.srv = nil
	}
	a.mcp.err, a.mcp.skill, a.mcp.skillErr = nil, "", nil
	a.mcp.mu.Lock()
	a.mcp.generation++
	if a.mcp.cancel != nil {
		a.mcp.cancel()
	}
	a.mcp.life, a.mcp.cancel = nil, nil
	ss := a.mcp.sessions
	a.mcp.sessions = nil
	a.mcp.mu.Unlock()
	for _, s := range ss {
		s.close(a.mcp.work.Done)
	}
}

// waitMCP is the final app-close barrier, after stopMCP has cancelled work.
func (a *App) waitMCP() { a.mcp.work.Wait() }

// mcpToken is the endpoint's bearer token, made the first time.
func (a *App) mcpToken() (string, error) {
	if b, err := a.kc.Get(keychain.MCPToken); err == nil && len(b) > 0 {
		return string(b), nil
	} else if err != nil && !errors.Is(err, keychain.ErrNotFound) {
		return "", err
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := "opswright_" + base64.RawURLEncoding.EncodeToString(b[:])
	return tok, a.kc.Set(keychain.MCPToken, []byte(tok))
}

// newMCPToken replaces the token; agents holding the old one are cut off.
func (a *App) newMCPToken() error {
	if err := a.kc.Delete(keychain.MCPToken); err != nil && !errors.Is(err, keychain.ErrNotFound) {
		return err
	}
	a.syncMCP()
	return errors.Join(a.mcp.err, a.mcp.skillErr)
}

// setMCP turns the endpoint on or off and saves it.
func (a *App) setMCP(on bool) error {
	s := a.settings
	s.MCPEnabled = on
	if on && !a.unlocked() {
		return keychain.ErrLocked
	}
	if err := a.ApplySettings(s); err != nil {
		return err
	}
	return a.mcp.err
}

// mcpConfig is what an agent's MCP settings need to reach the endpoint.
func (a *App) mcpConfig() string {
	if a.mcp.srv == nil {
		return ""
	}
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"opswright": map[string]any{
		"type":    "http",
		"url":     a.mcp.srv.URL(),
		"headers": map[string]string{"Authorization": "Bearer " + a.mcp.token},
	}}}, "", "  ")
	return string(b)
}

// mcpSessionList is a copy of the agents' connections, oldest first.
func (a *App) mcpSessionList() []mcpSession {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	out := make([]mcpSession, 0, len(a.mcp.sessions))
	for _, s := range a.mcp.sessions {
		out = append(out, mcpSession{id: s.id, host: s.host, since: s.since})
	}
	return out
}

// dropMCPSession closes one agent connection; false when there is none.
func (a *App) dropMCPSession(id string) bool {
	a.mcp.mu.Lock()
	i := slices.IndexFunc(a.mcp.sessions, func(s *mcpSession) bool { return s.id == id })
	var s *mcpSession
	if i >= 0 {
		s = a.mcp.sessions[i]
		a.mcp.sessions = slices.Delete(a.mcp.sessions, i, i+1)
	}
	a.mcp.mu.Unlock()
	if s == nil {
		return false
	}
	s.close(a.mcp.work.Done)
	a.invalidate()
	return true
}

func (a *App) mcpSession(id string) (*mcpSession, error) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	for _, s := range a.mcp.sessions {
		if s.id == id {
			return s, nil
		}
	}
	return nil, fmt.Errorf("no session %q; call connect first", id)
}

const mcpInstructions = "Opswright holds the user's saved SSH hosts. Call list_groups or list_hosts to find a host, connect with its id to get a session_id, then run_command on that session and disconnect when done. Passwords, keys and passphrases are never revealed; a host that needs one typed is refused. Every command runs on a real server: prefer read-only commands and ask the user before anything destructive. A host whose list_hosts elevate is true may run as root: connect with elevate \"on\" or \"auto\", or run_command with as_root, but only when the task really needs root, and ask the user first. \"auto\" runs a denied command as root again only when it is read-only; anything that can change the server has to ask for as_root."

// mcpHandler is the endpoint and its tools. The tools run on the server's
// goroutines: they read the store, the keychain and the pool, all safe
// for that, and never the UI's state.
func (a *App) mcpHandler(token string) *mcp.Handler {
	a.mcp.mu.Lock()
	if a.mcp.life == nil {
		a.mcp.life, a.mcp.cancel = context.WithCancel(context.Background())
	}
	life := a.mcp.life
	a.mcp.mu.Unlock()
	if a.audit == nil && a.p.DataDir != "" {
		a.audit = audit.New(a.p.DataDir)
	}
	aud := a.audit
	version := a.p.Version
	if version == "" {
		version = "dev"
	}
	specs := tool.For(tool.AgentAPI)
	tools := make([]mcp.Tool, 0, len(specs))
	for _, s := range specs {
		tools = append(tools, mcp.Tool{
			Name:        s.Name,
			Description: s.Description,
			Schema:      s.Schema(tool.AgentAPI),
			Call:        a.mcpTool(s.Name, life, aud),
		})
	}
	return &mcp.Handler{Name: "opswright", Version: version, Instructions: mcpInstructions, Token: token, Tools: tools}
}

// mcpTool is the tool named name, wired to this app. connect runs under
// life, so stopping the endpoint cancels a connection in progress.
func (a *App) mcpTool(name string, life context.Context, aud *audit.Log) func(context.Context, json.RawMessage) (string, error) {
	switch name {
	case "list_groups":
		return func(context.Context, json.RawMessage) (string, error) { return a.mcpGroups(), nil }
	case "list_hosts":
		return a.mcpHosts
	case "connect":
		return func(ctx context.Context, raw json.RawMessage) (string, error) {
			request := ctx
			ctx, cancel := context.WithCancel(life)
			defer cancel()
			stop := context.AfterFunc(request, cancel)
			defer stop()
			if request.Err() != nil {
				return "", request.Err()
			}
			if life.Err() != nil {
				return "", life.Err()
			}
			return a.mcpConnect(ctx, raw)
		}
	case "run_command":
		return func(ctx context.Context, raw json.RawMessage) (string, error) { return a.mcpRun(ctx, raw, aud) }
	case "list_sessions":
		return func(context.Context, json.RawMessage) (string, error) { return a.mcpSessions(), nil }
	case "disconnect":
		return a.mcpDisconnect
	}
	return func(context.Context, json.RawMessage) (string, error) {
		return "", fmt.Errorf("no implementation for tool %q", name)
	}
}

func toJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

type mcpHostInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// Protocol is "ssh", "telnet" or "serial": agents connect to SSH
	// hosts only.
	Protocol string `json:"protocol"`
	// Elevate is whether agents may run as root on this host: a su
	// password is saved for it (Host.TerminalSu, keychain.HostElevate).
	// connect with elevate "on" or "auto", or run_command with as_root,
	// works only where it is true.
	Elevate bool `json:"elevate"`
}

func (a *App) mcpHostOf(h assets.Host) mcpHostInfo {
	port := h.Port
	if port == 0 {
		port = h.Protocol.DefaultPort()
	}
	proto := string(h.Protocol)
	if h.SSH() {
		proto = "ssh"
	}
	return mcpHostInfo{ID: h.ID, Name: h.Label(), Group: h.Group, Address: h.Address, Port: port, Protocol: proto, Elevate: a.agentElevate(h) == nil}
}

func (a *App) mcpGroups() string {
	type group struct {
		Name  string `json:"name"`
		Hosts int    `json:"hosts"`
	}
	count := map[string]int{}
	for _, h := range a.store.List() {
		count[h.Group]++
	}
	groups := []group{}
	for _, g := range a.store.Groups() {
		groups = append(groups, group{g, count[g]})
	}
	return toJSON(map[string]any{"groups": groups, "ungrouped_hosts": count[""]})
}

func (a *App) mcpHosts(_ context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Group *string `json:"group"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	hosts := []mcpHostInfo{}
	for _, h := range a.store.List() {
		if args.Group == nil || h.Group == *args.Group {
			hosts = append(hosts, a.mcpHostOf(h))
		}
	}
	return toJSON(map[string]any{"hosts": hosts}), nil
}

// mcpLogin is how h logs in for an agent: only what is saved, never what
// was typed this run. The gateway (and the host, when the gateway
// forwards) is checked up front, as the pool may already hold a
// connection the user typed a password for.
func (a *App) mcpLogin(h assets.Host) error {
	if _, ok := a.gatewayFor(h); h.GatewayID != "" && !ok {
		return errMCPNeedsInput
	}
	for _, hop := range a.loginHops(h) {
		switch hop.Auth {
		case assets.AuthAgent, assets.AuthNone:
		case assets.AuthPassword, assets.AuthKey:
			if _, err := a.hostCredentials(hop, nil); err != nil {
				if errors.Is(err, session.ErrNoCredentials) || errors.Is(err, errMCPNeedsInput) {
					return errMCPNeedsInput
				}
				return err
			}
		case assets.AuthCredential:
			cr, ok := a.store.Credential(hop.CredentialID)
			if !ok || cr.AskPassphrase {
				return errMCPNeedsInput
			}
		case assets.AuthAsk:
			if !a.lkMCP.Load() {
				return errMCPNeedsInput
			}
		default:
			return errMCPNeedsInput
		}
	}
	return nil
}

// mcpCredentials reads h's saved secrets from the keychain for the dial;
// they go to the SSH handshake and nowhere else.
func (a *App) mcpCredentials(h assets.Host) (session.Credentials, error) {
	var out session.Credentials
	if h.Auth == assets.AuthPassword || h.Auth == assets.AuthKey {
		return a.hostCredentials(h, nil)
	}
	if h.Auth == assets.AuthAgent {
		out.Agent = true
		return out, nil
	}
	if h.Auth == assets.AuthNone {
		out.None = true
		return out, nil
	}
	if h.Auth == assets.AuthAsk && a.lkMCP.Load() {
		// What is typed is never used here; only what signs unasked.
		a.localKeyCredentials(&out, h, nil)
		return out, nil
	}
	cr, ok := a.store.Credential(h.CredentialID)
	if h.Auth != assets.AuthCredential || !ok || cr.AskPassphrase {
		return out, errMCPNeedsInput
	}
	out.User = cr.User
	switch cr.Kind {
	case assets.CredPassword:
		b, err := a.kc.Get(keychain.Cred(cr.ID, keychain.Password))
		if err != nil {
			return out, errMCPNeedsInput
		}
		out.Password = string(b)
	case assets.CredKey:
		key, err := a.kc.Get(keychain.Cred(cr.ID, keychain.PrivateKey))
		if err != nil {
			return out, errMCPNeedsInput
		}
		out.PrivateKey, out.Certificate = key, []byte(cr.Certificate)
		out.Passphrase, err = a.kc.Get(keychain.Cred(cr.ID, keychain.Passphrase))
		if err != nil && cr.Encrypted {
			return out, errMCPNeedsInput
		}
	}
	return out, nil
}

func (a *App) mcpConnect(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		HostID  string `json:"host_id"`
		Elevate string `json:"elevate"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	elevate, err := mcpElevateMode(args.Elevate)
	if err != nil {
		return "", err
	}
	h, ok := a.store.Get(args.HostID)
	if !ok {
		return "", fmt.Errorf("no host %q; see list_hosts", args.HostID)
	}
	if !h.SSH() {
		return "", fmt.Errorf("host %q is a %s host; agents connect to SSH hosts only", args.HostID, h.Protocol)
	}
	if elevate != "off" {
		if err := a.mcpMayRoot("connect", h); err != nil {
			return "", err
		}
	}
	if err := a.mcpLogin(h); err != nil {
		return "", err
	}
	a.mcp.mu.Lock()
	if err := ctx.Err(); err != nil {
		a.mcp.mu.Unlock()
		return "", err
	}
	if len(a.mcp.sessions)+a.mcp.pending >= mcpMaxSessions {
		a.mcp.mu.Unlock()
		return "", fmt.Errorf("%d sessions are open or connecting; disconnect one first", mcpMaxSessions)
	}
	a.mcp.pending++
	a.mcp.work.Add(1)
	generation := a.mcp.generation
	if a.mcp.life == nil {
		a.mcp.life, a.mcp.cancel = context.WithCancel(context.Background())
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.mcp.life, cancel)
	a.mcp.mu.Unlock()
	defer cancel()
	defer stop()
	reserved := true
	defer func() {
		if reserved {
			a.mcp.mu.Lock()
			a.mcp.pending--
			a.mcp.mu.Unlock()
		}
		a.mcp.work.Done()
	}()
	cfg := a.hostConfig(h, nil, func(context.Context) (session.Credentials, error) { return a.mcpCredentials(h) })
	for i := range cfg.Jumps {
		id := cfg.Jumps[i].ID
		cfg.Jumps[i].Credentials = func(context.Context) (session.Credentials, error) {
			j, ok := a.store.Get(id)
			if !ok {
				return session.Credentials{}, errMCPNeedsInput
			}
			return a.mcpCredentials(j)
		}
	}
	client, release, err := a.pool.Acquire(ctx, a.poolKey(h), cfg)
	if err != nil {
		return "", mcpDialErr(err)
	}
	execOK := a.gatewayExecChannel(h)
	// "on" makes the session root up front, so a session that cannot be
	// elevated fails here rather than at the first command.
	var rootRun commandRunner
	var rootRel func()
	if elevate == "on" {
		rootRun, rootRel, err = a.openRootShell(ctx, client, h)
		if err != nil {
			release()
			return "", err
		}
	}
	a.mcp.mu.Lock()
	if ctx.Err() != nil || generation != a.mcp.generation {
		a.mcp.mu.Unlock()
		if rootRel != nil {
			rootRel()
		}
		release()
		return "", context.Canceled
	}
	lifeCtx, lifeCancel := context.WithCancel(a.mcp.life)
	s := &mcpSession{host: h, client: client, execOK: execOK, elevate: elevate, release: release, since: time.Now(), life: &mcpSessionLife{ctx: lifeCtx, cancel: lifeCancel, done: make(chan struct{})}}
	if !execOK {
		s.shell = &mcpShell{}
	}
	s.root = &mcpShell{run: rootRun, release: rootRel}
	a.mcp.next++
	s.id = "s" + strconv.Itoa(a.mcp.next)
	a.mcp.pending--
	reserved = false
	a.mcp.work.Add(1)
	a.mcp.sessions = append(a.mcp.sessions, s)
	a.mcp.mu.Unlock()
	a.invalidate()
	return toJSON(map[string]any{"session_id": s.id, "host": a.mcpHostOf(h), "elevate": s.elevate}), nil
}

// mcpDialErr says why a connection failed, in words for the agent.
func mcpDialErr(err error) error {
	var changed *session.HostKeyChangedError
	switch {
	case errors.As(err, &changed):
		return fmt.Errorf("the host key of %s changed; Opswright refused to connect. Only the user can review and trust the new key, in Opswright", changed.Host)
	case errors.Is(err, errMCPNeedsInput), errors.Is(err, session.ErrNoCredentials),
		errors.Is(err, session.ErrPassphraseNeeded), errors.Is(err, session.ErrPassphraseWrong),
		errors.As(err, new(*session.LocalKeyError)), errors.As(err, new(*session.KeysRefusedError)):
		return errMCPNeedsInput
	}
	return fmt.Errorf("connect failed: %v", err)
}

// mcpShellRun runs one command over the session's private shell, dialing
// it on first use. shell.mu serializes runs, since a shell takes one
// command at a time; the same shell runner serves the AI tools.
func (a *App) mcpShellRun(ctx context.Context, s *mcpSession, cmd, dir string, out io.Writer, timeout time.Duration) (int, error) {
	return shellRun(ctx, s.shell, func(ctx context.Context) (commandRunner, func(), error) {
		run, rel, err := a.dialShellRunner(ctx, s.host, nil)
		if err != nil {
			err = mcpDialErr(err)
		}
		return run, rel, err
	}, cmd, dir, out, timeout)
}

// mcpRootRun runs one command over the session's root shell, opening it
// on first use. root.mu serializes runs, since a shell takes one command
// at a time; the shell's stderr shares the pty, so out carries both.
func (a *App) mcpRootRun(ctx context.Context, s *mcpSession, cmd, dir string, out io.Writer, timeout time.Duration) (int, error) {
	return shellRun(ctx, s.root, func(ctx context.Context) (commandRunner, func(), error) {
		return a.openRootShell(ctx, s.client, s.host)
	}, cmd, dir, out, timeout)
}

// shellRun runs one command over sh, dialing it on first use and keeping
// the runner for the next command. sh.mu serializes runs, since a shell
// takes one command at a time.
func shellRun(ctx context.Context, sh *mcpShell, dial func(context.Context) (commandRunner, func(), error), cmd, dir string, out io.Writer, timeout time.Duration) (int, error) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.run == nil {
		run, rel, err := dial(ctx)
		if err != nil {
			return -1, err
		}
		sh.run, sh.release = run, rel
	}
	return sh.run.RunWithTimeout(ctx, cmd, dir, out, out, timeout)
}

// mcpAttempt is one run of an agent's command and what it printed.
type mcpAttempt struct {
	code    int
	err     error
	text    string
	limited bool
	bytes   int64
}

// mcpElevateMode reads connect's elevate argument: "off" (the default),
// "auto" or "on".
func mcpElevateMode(s string) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(s)); mode {
	case "", "off":
		return "off", nil
	case "auto", "on":
		return mode, nil
	}
	return "", fmt.Errorf("elevate must be off, auto or on, not %q", s)
}

// mcpNeedsRoot says the output of a command that failed reads like it
// needed root: what Linux and BSD shells print for a denied write or a
// privileged operation. It is only what makes "auto" look at a command
// again, and only once per command: whether that command may run a second
// time, as root, is settled in mcpRun.
func mcpNeedsRoot(s string) bool {
	l := strings.ToLower(s)
	for _, p := range []string{"permission denied", "operation not permitted", "must be root", "are you root", "need to be root", "access denied"} {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// mcpMayRoot refuses a root request on a tool the registry does not mark
// CanRoot, then checks the host can elevate at all: a su password is
// saved for it. Every root request of the agent's tools goes through here.
func (a *App) mcpMayRoot(toolName string, h assets.Host) error {
	s, _ := tool.Get(toolName)
	if !s.CanRoot {
		return fmt.Errorf("%s cannot run as root", toolName)
	}
	return a.agentElevate(h)
}

func (a *App) mcpRun(ctx context.Context, raw json.RawMessage, aud *audit.Log) (string, error) {
	var args struct {
		SessionID string `json:"session_id"`
		Command   string `json:"command"`
		Dir       string `json:"dir"`
		AsRoot    bool   `json:"as_root"`
		Timeout   int    `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	if strings.TrimSpace(args.Command) == "" {
		return "", errors.New("empty command")
	}
	a.mcp.mu.Lock()
	var s *mcpSession
	for _, candidate := range a.mcp.sessions {
		if candidate.id == args.SessionID {
			s = candidate
			break
		}
	}
	if s == nil {
		a.mcp.mu.Unlock()
		return "", fmt.Errorf("no session %q; call connect first", args.SessionID)
	}
	s.life.runs.Add(1)
	a.mcp.mu.Unlock()
	defer s.life.runs.Done()
	// A command runs as root when it asks to or when the session does. The
	// host is checked here as well as at connect, since it may have been
	// edited since.
	asRoot := args.AsRoot || s.elevate == "on"
	if asRoot {
		if err := a.mcpMayRoot("run_command", s.host); err != nil {
			return "", err
		}
	}
	if aud == nil {
		return "", errors.New("audit unavailable; command was not executed")
	}
	start := time.Now()
	if err := aud.Prepare(start); err != nil {
		return "", mcpAuditError{"audit unavailable; command was not executed", err}
	}
	timeout := mcpTimeout
	if args.Timeout > 0 {
		timeout = commandTimeoutSeconds(args.Timeout)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.life.ctx, cancel)
	defer stop()
	if s.life.ctx.Err() != nil {
		cancel()
	}
	// The command is decided without asking anyone, and both records say
	// so, in the same vocabulary a gate writes.
	engine := policy.NewEngine()
	scope := policy.Scope{WritableRoots: s.host.AIPolicy.WritableRoots, Sensitive: s.host.AIPolicy.Sensitive}
	meta := policy.Meta{SessionID: "mcp-" + s.id, PaneID: "mcp", Agent: "mcp", Host: s.host.ID, Now: func() time.Time { return start }}
	action := func(root bool) policy.Action {
		return policy.Action{Where: policy.Remote, Tool: "run_command", Command: args.Command, Dir: args.Dir, Root: root}
	}
	settled := func(root bool) policy.Verdict {
		return policy.Verdict{
			Decision: policy.Decision{Grade: engine.Classify(action(root), scope), By: policy.ByNoAsk},
			Run:      true,
		}
	}
	started := policy.RecordOf(meta, action(asRoot), settled(asRoot), "")
	started.Mode, started.Verdict = mcpMode, "started"
	if err := aud.Record(started); err != nil {
		return "", mcpAuditError{"audit unavailable; command was not executed", err}
	}
	firstAt := time.Now()
	used := a.mcpAttempt(runCtx, s, args.Command, args.Dir, asRoot, timeout, cancel)
	firstDur := time.Since(firstAt)
	elevated := asRoot
	note := ""
	if s.elevate == "auto" && !asRoot && used.err == nil && used.code != 0 && !used.limited && mcpNeedsRoot(used.text) {
		// Running a command again repeats whatever it already did, this
		// time as root, so only one the rules grade as read-only may be
		// run twice; one that can change the server is left to the agent
		// to ask for with as_root. The denied attempt is recorded before
		// the root run, so the log shows that the command ran twice, and
		// why.
		if grade := engine.Classify(action(false), scope); grade.Risk != policy.RiskReadOnly {
			note = "the command was denied as the login user; it can change the server, so it was not run again as root: ask for as_root if it needs root"
		} else if err := a.mcpMayRoot("run_command", s.host); err != nil {
			note = err.Error()
		} else if err := mcpRecordDenied(aud, started, used, firstDur); err != nil {
			return "", errors.Join(used.err, mcpAuditError{"command execution finished but audit recording failed; do not retry the command automatically", err})
		} else if second := a.mcpAttempt(runCtx, s, args.Command, args.Dir, true, timeout, cancel); second.err != nil {
			note = second.err.Error()
		} else {
			used, elevated = second, true
			note = "the command was denied as the login user; it ran again as root"
		}
	}
	text := used.text
	if note != "" {
		text = joinOut(note, text)
	}
	rec := policy.RecordOf(meta, action(elevated), settled(elevated), "")
	exit := used.code
	rec.Mode, rec.ExitCode, rec.DurationMS, rec.OutputBytes = mcpMode, &exit, time.Since(start).Milliseconds(), used.bytes
	if used.code < 0 {
		rec.Verdict = "cancelled"
	}
	if recordErr := aud.Record(rec); recordErr != nil {
		return "", errors.Join(used.err, mcpAuditError{"command execution finished but audit recording failed; do not retry the command automatically", recordErr})
	}
	switch {
	case used.limited && ctx.Err() == nil:
		return "", errors.New(joinOut("output passed 1 MiB; the command was stopped", text))
	case errors.Is(used.err, context.DeadlineExceeded):
		return "", errors.New(joinOut(fmt.Sprintf("timed out after %s; the command was stopped", timeout), text))
	case used.err != nil:
		return "", errors.New(joinOut(used.err.Error(), text))
	}
	return toJSON(map[string]any{"exit_code": used.code, "output": text, "as_root": elevated}), nil
}

// mcpRecordDenied records the attempt that was denied as the login user and
// is about to run again as root, from the record the command started with:
// "auto" only ever retries a command that ran as the login user, so that
// record is this attempt's own. Without it the log would show only the
// root run, and not that the command ran twice.
func mcpRecordDenied(aud *audit.Log, started policy.AuditRecord, used mcpAttempt, dur time.Duration) error {
	rec := started
	exit := used.code
	rec.Verdict = "retried-as-root"
	rec.ExitCode, rec.DurationMS, rec.OutputBytes = &exit, dur.Milliseconds(), used.bytes
	return aud.Record(rec)
}

// mcpAttempt runs the command once, as root or as the login user, and
// returns what it printed.
func (a *App) mcpAttempt(ctx context.Context, s *mcpSession, cmd, dir string, root bool, timeout time.Duration, cancel context.CancelFunc) mcpAttempt {
	out := &commandOutput{remaining: (1 << 20) - 4096, cancel: cancel}
	counted := &remote.CountingWriter{W: out}
	var code int
	var err error
	if root {
		code, err = a.mcpRootRun(ctx, s, cmd, dir, counted, timeout)
	} else if s.execOK {
		code, err = remote.New(s.client, remote.Options{CommandTimeout: timeout, TurnTimeout: remote.MaxCommandTimeout}).Run(ctx, cmd, dir, counted, counted)
	} else {
		code, err = a.mcpShellRun(ctx, s, cmd, dir, counted, timeout)
	}
	text, limited := out.result()
	return mcpAttempt{code: code, err: err, text: text, limited: limited, bytes: counted.Bytes()}
}

func (a *App) mcpSessions() string {
	type info struct {
		SessionID string      `json:"session_id"`
		Host      mcpHostInfo `json:"host"`
		Since     time.Time   `json:"since"`
	}
	list := []info{}
	for _, s := range a.mcpSessionList() {
		list = append(list, info{s.id, a.mcpHostOf(s.host), s.since.UTC().Truncate(time.Second)})
	}
	return toJSON(map[string]any{"sessions": list})
}

func (a *App) mcpDisconnect(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	s, err := a.mcpSession(args.SessionID)
	if err != nil {
		return "", err
	}
	if !a.dropMCPSession(args.SessionID) {
		return "", fmt.Errorf("no session %q", args.SessionID)
	}
	select {
	case <-s.life.done:
		return toJSON(map[string]any{"disconnected": args.SessionID}), nil
	case <-ctx.Done():
		return "", fmt.Errorf("session cancellation requested; cleanup continues: %w", ctx.Err())
	}
}

// Keep the cause inspectable without exposing local audit paths to the agent.
type mcpAuditError struct {
	stage string
	cause error
}

func (e mcpAuditError) Error() string { return e.stage }
func (e mcpAuditError) Unwrap() error { return e.cause }
