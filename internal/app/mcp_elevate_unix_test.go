//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/lvbibir/opswright/internal/ai/agent"
	"github.com/lvbibir/opswright/internal/ai/audit"
	"github.com/lvbibir/opswright/internal/ai/llm"
	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// fakeSuDir writes a su and an id into a temp folder: su asks for "rootpw"
// and, when it is given, starts a shell the pair mark as root's, so the
// elevation's own id check sees 0. id prints 0 only in that shell and 1000
// everywhere else, whatever user the test itself runs as.
func fakeSuDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("su", "#!/bin/sh\nprintf 'Password: '\nread -r p\n"+
		"[ \"$p\" = 'rootpw' ] || { printf 'su: Authentication failure\\n' >&2; exit 1; }\n"+
		"FAKE_ROOT=1; export FAKE_ROOT\nexec /bin/sh\n")
	write("id", "#!/bin/sh\n[ -n \"$FAKE_ROOT\" ] && echo 0 || echo 1000\n")
	// ls is read-only by the rules: it is denied as the login user,
	// whatever user the test itself runs as, and works as root.
	write("ls", "#!/bin/sh\n[ -n \"$FAKE_ROOT\" ] || { echo 'ls: cannot open directory: Permission denied' >&2; exit 2; }\necho root-ok\n")
	// apt is a command that changes the server: denied, and never run again
	// as root on its own.
	write("apt", "#!/bin/sh\necho 'E: Could not open lock file: Permission denied' >&2\nexit 100\n")
	return dir
}

// shellOnPath is bashShell with dir first on the shell's PATH, so the
// shell finds the fake su and id. The shell starts without rc files, which
// would otherwise reset PATH.
func shellOnPath(dir string) sshtest.Shell {
	return func(ch ssh.Channel, _ sshtest.PTY, resize <-chan sshtest.PTY) int {
		cmd := exec.Command("/bin/bash", "--noprofile", "--norc")
		env := make([]string, 0, len(os.Environ())+1)
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "PATH=") {
				env = append(env, e)
			}
		}
		cmd.Env = append(env, "PATH="+dir+":"+os.Getenv("PATH"))
		ptmx, err := pty.Start(cmd)
		if err != nil {
			return 127
		}
		defer ptmx.Close()
		go func() {
			for p := range resize {
				pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)})
			}
		}()
		go io.Copy(ptmx, ch)
		io.Copy(ch, ptmx)
		return 0
	}
}

// elevateHost reaches a bastion whose shell has a fake su, and saves a su
// password for the host so agents may elevate: elevation reuses the host's
// own su password, and an empty savePw leaves the host without one. The
// host says its own terminals become root either way: that, and not the
// password alone, is what agents are refused without.
func elevateHost(t *testing.T, a *App, savePw string) assets.Host {
	t.Helper()
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	srv.Exec = nil // a bastion: every command goes over a shell
	srv.Shell = shellOnPath(fakeSuDir(t))
	h := routedGateway(t, a, srv, "demo")
	h.TerminalSu = true
	if h, err = a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	if savePw != "" {
		if err := a.kc.Set(keychain.HostElevate(h.ID), []byte(savePw)); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// connectMCPElevate connects with a given elevate mode; the error is the
// one an agent would read.
func connectMCPElevate(t *testing.T, a *App, h assets.Host, mode string) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"host_id": h.ID, "elevate": mode})
	text, err := a.mcpConnect(context.Background(), raw)
	if err != nil {
		return "", err
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out.SessionID, nil
}

type mcpRunOut struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	AsRoot   bool   `json:"as_root"`
}

// runMCPCommand runs one command on the session.
func runMCPCommand(t *testing.T, a *App, id, command string, asRoot bool) (mcpRunOut, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"session_id": id, "command": command, "as_root": asRoot})
	text, err := a.mcpRun(context.Background(), raw, audit.New(a.p.DataDir))
	if err != nil {
		return mcpRunOut{}, err
	}
	var out mcpRunOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

// denyAsUser is read-only and fails with a permission error unless it runs
// as root: the shape "auto" recognises and runs again.
const denyAsUser = "ls /root"

// changeAsUser is a command that changes the server, denied as the login
// user: "auto" never runs it a second time, as root, on its own.
const changeAsUser = "apt install nginx"

func TestMCPElevateOnRunsEveryCommandAsRoot(t *testing.T) {
	a, _ := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	defer func() { a.stopMCP(); a.waitMCP() }()
	id, err := connectMCPElevate(t, a, h, "on")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runMCPCommand(t, a, id, "id -u", false)
	if err != nil || !out.AsRoot || out.ExitCode != 0 || strings.TrimSpace(out.Output) != "0" {
		t.Fatalf("elevate on: %+v %v", out, err)
	}
	recs, err := audit.New(a.p.DataDir).Read(audit.Filter{Host: h.ID})
	if err != nil || len(recs) != 2 || !recs[len(recs)-1].AsRoot {
		t.Fatalf("audit %+v %v", recs, err)
	}
}

func TestMCPRunCommandAsRootOneOff(t *testing.T) {
	a, _ := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	defer func() { a.stopMCP(); a.waitMCP() }()
	id, err := connectMCPElevate(t, a, h, "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runMCPCommand(t, a, id, "id -u", true)
	if err != nil || !out.AsRoot || strings.TrimSpace(out.Output) != "0" {
		t.Fatalf("as_root: %+v %v", out, err)
	}
	// The same session's next command is the login user's again.
	out, err = runMCPCommand(t, a, id, "id -u", false)
	if err != nil || out.AsRoot || strings.TrimSpace(out.Output) != "1000" {
		t.Fatalf("login user: %+v %v", out, err)
	}
}

func TestMCPAutoElevatesWhenTheCommandIsDenied(t *testing.T) {
	a, _ := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	defer func() { a.stopMCP(); a.waitMCP() }()
	id, err := connectMCPElevate(t, a, h, "auto")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runMCPCommand(t, a, id, denyAsUser, false)
	if err != nil || !out.AsRoot || out.ExitCode != 0 || !strings.Contains(out.Output, "root-ok") || !strings.Contains(out.Output, "ran again as root") {
		t.Fatalf("auto: %+v %v", out, err)
	}
	// The attempt that was denied is in the log before the root run, so it
	// shows the command ran twice and why.
	recs, err := audit.New(a.p.DataDir).Read(audit.Filter{Host: h.ID})
	if err != nil {
		t.Fatal(err)
	}
	var denied, root int
	for _, rec := range recs {
		switch {
		case rec.Verdict == "retried-as-root":
			denied++
			if rec.AsRoot || rec.ExitCode == nil || *rec.ExitCode == 0 {
				t.Fatalf("the denied attempt: %+v", rec)
			}
		case rec.AsRoot && rec.ExitCode != nil:
			root++
		}
	}
	if denied != 1 || root != 1 {
		t.Fatalf("audit %+v", recs)
	}
	// A command that is not denied is not elevated.
	out, err = runMCPCommand(t, a, id, "id -u", false)
	if err != nil || out.AsRoot || strings.TrimSpace(out.Output) != "1000" {
		t.Fatalf("auto leaves the login user's commands alone: %+v %v", out, err)
	}
}

// TestMCPAutoLeavesACommandThatChangesTheServer: a command that can change
// the server is never run a second time as root on its own, however its
// failure reads: the agent has to ask for as_root.
func TestMCPAutoLeavesACommandThatChangesTheServer(t *testing.T) {
	a, _ := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	defer func() { a.stopMCP(); a.waitMCP() }()
	id, err := connectMCPElevate(t, a, h, "auto")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runMCPCommand(t, a, id, changeAsUser, false)
	if err != nil || out.AsRoot || out.ExitCode != 100 || !strings.Contains(out.Output, "was not run again as root") {
		t.Fatalf("auto retried a command that changes the server: %+v %v", out, err)
	}
	recs, err := audit.New(a.p.DataDir).Read(audit.Filter{Host: h.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if rec.Verdict == "retried-as-root" || rec.AsRoot {
			t.Fatalf("the command ran as root: %+v", recs)
		}
	}
	// Asking for it is what runs it as root.
	out, err = runMCPCommand(t, a, id, changeAsUser, true)
	if err != nil || !out.AsRoot {
		t.Fatalf("as_root: %+v %v", out, err)
	}
}

func TestMCPElevateRefusals(t *testing.T) {
	a, _ := newTestApp(t)
	nopw := elevateHost(t, a, "")
	wrong := elevateHost(t, a, "nope")
	withpw := elevateHost(t, a, "rootpw")
	defer func() { a.stopMCP(); a.waitMCP() }()

	if _, err := connectMCPElevate(t, a, nopw, "on"); err == nil || !strings.Contains(err.Error(), "no su password is saved") {
		t.Fatalf("no saved password: %v", err)
	}
	if _, err := connectMCPElevate(t, a, wrong, "on"); err == nil || !strings.Contains(err.Error(), "su refused the password") {
		t.Fatalf("a refused password: %v", err)
	}
	if _, err := connectMCPElevate(t, a, nopw, "sometimes"); err == nil || !strings.Contains(err.Error(), "elevate must be off, auto or on") {
		t.Fatalf("a bad mode: %v", err)
	}
	// as_root on a session of a host without a saved password is refused too.
	id, err := connectMCPElevate(t, a, nopw, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runMCPCommand(t, a, id, "id -u", true); err == nil || !strings.Contains(err.Error(), "no su password is saved") {
		t.Fatalf("as_root without a password: %v", err)
	}
	// A host with a su password is listed to agents as elevatable, one
	// without as not. A saved password that su will refuse still counts:
	// that it works is only known when su asks.
	text, err := a.mcpHosts(context.Background(), json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	var hosts struct {
		Hosts []mcpHostInfo `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(text), &hosts); err != nil {
		t.Fatal(err)
	}
	for _, got := range hosts.Hosts {
		want := got.ID == withpw.ID || got.ID == wrong.ID
		if got.Elevate != want {
			t.Fatalf("host %s listed elevate=%v, want %v: %s", got.ID, got.Elevate, want, text)
		}
	}
}

// TestAssistantRunCommandAsRoot: the built-in assistant's run_command with
// as_root runs through a root shell where a su password is saved, and is
// refused with a clear reason where none is.
func TestAssistantRunCommandAsRoot(t *testing.T) {
	a, tt := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	id, err := a.Connect(h.ID, openAt{})
	if err != nil {
		t.Fatal(err)
	}
	c := a.conns[id]
	waitFor(t, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
	tools := newHostTools(a, c)
	defer tools.end()
	ctx := context.Background()
	out, code, err := tools.Call(ctx, "run_command", json.RawMessage(`{"command":"id -u","as_root":true}`))
	if err != nil || code != 0 || strings.TrimSpace(out) != "0" {
		t.Fatalf("assistant as_root: %q code %d err %v", out, code, err)
	}

	nopw := elevateHost(t, a, "")
	fid, err := a.Connect(nopw.ID, openAt{})
	if err != nil {
		t.Fatal(err)
	}
	fc := a.conns[fid]
	waitFor(t, tt, "connected", func() bool { return fc.s.Status().State == session.Connected })
	tf := newHostTools(a, fc)
	defer tf.end()
	out, code, err = tf.Call(ctx, "run_command", json.RawMessage(`{"command":"id -u","as_root":true}`))
	if err != nil || code == 0 || !strings.Contains(out, "no su password is saved") {
		t.Fatalf("assistant as_root without a password: %q code %d err %v", out, code, err)
	}
}

// TestAssistantAsRootAsksThenRuns: run_command's as_root is a boolean the
// assistant accepts; in ask mode the user is asked before it runs, and once
// allowed the command really runs as root and the audit says so.
func TestAssistantAsRootAsksThenRuns(t *testing.T) {
	a, tt := newTestApp(t)
	h := elevateHost(t, a, "rootpw")
	consentHost(t, a, h.ID)
	t.Cleanup(a.StopAllAI)
	a.newModel = scripted(
		toolCall("c1", "run_command", `{"command":"id -u","as_root":true,"reason":"who"} `),
		llm.Message{Role: "assistant", Content: "done"},
	)
	id := openAIPane(t, a, h.ID)
	tt.Frame()
	a.SendAI(id, "run id -u as root")
	waitFor(t, tt, "root approval", func() bool { return tt.HasText("Allow once") })
	mustClick(t, tt, "Allow once")
	waitFor(t, tt, "the turn to end", func() bool { return !a.conns[id].ai.running })
	var card agent.ToolCard
	for _, it := range a.conns[id].ai.items {
		if strings.TrimSpace(it.tool.Command) == "id -u" {
			card = it.tool
		}
	}
	if card.Exit != 0 || strings.TrimSpace(card.Output) != "0" {
		t.Fatalf("card %+v", card)
	}
	if body := readAudit(t, a.p.DataDir); !strings.Contains(body, `"as_root":true`) || !strings.Contains(body, `"command":"id -u"`) {
		t.Fatalf("audit %s", body)
	}
}
