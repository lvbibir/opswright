//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lvbibir/opswright/internal/ai/audit"
	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/sshtest"
)

// routedGateway sets up a routed gateway (DirectTCPIP false) and the host
// reached through it, logging in with the gateway's saved credential.
func routedGateway(t *testing.T, a *App, srv *sshtest.Server, login string) assets.Host {
	t.Helper()
	a.known.Add(srv.Addr, srv.HostKey.PublicKey())
	// The name carries the server's address, so a test that sets up more
	// than one bastion does not collide with itself.
	name := "bastion " + srv.Addr
	cr, err := a.store.SaveCredential(assets.Credential{Name: name, Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.Cred(cr.ID, keychain.Password), []byte("secret")); err != nil {
		t.Fatal(err)
	}
	host, port := splitAddr(t, srv.Addr)
	gw, err := a.store.SaveGateway(assets.Gateway{Name: name, Address: host, Port: port, User: "liuzhijie", CredentialID: cr.ID, Login: login})
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.store.Add(assets.Host{Name: "zabbix", Address: "192.168.8.40", User: "sysadm", Auth: assets.AuthAsk, GatewayID: gw.ID})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestMCPConnectRoutedGateway: a routed gateway logs the host's connection
// in with the gateway's saved credential, read through gatewayCredentials
// with no conn (an agent's). It must read the saved secret, not
// dereference the nil conn, and carry the composed login name.
func TestMCPConnectRoutedGateway(t *testing.T) {
	const login = "liuzhijie@sysadm@192.168.8.40"
	srv, err := sshtest.Start("127.0.0.1:0", login, "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	a, _ := newTestApp(t)
	h := routedGateway(t, a, srv, "")
	// connect reads the gateway's saved credential with no conn (an
	// agent's), carries the composed login name, and needs no shell.
	connectMCPTest(t, a, h)
	a.stopMCP()
	a.waitMCP()
}

// TestMCPRunsCommandsOverShellOnBastion: a gateway that routes and refuses
// the exec channel (a bastion that serves only a shell) runs the agent's
// run_command over a shell runner, the same way the AI tools do.
func TestMCPRunsCommandsOverShellOnBastion(t *testing.T) {
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	srv.Exec = nil // no exec channel, as a bastion that only routes
	srv.Shell = bashShell
	a, _ := newTestApp(t)
	h := routedGateway(t, a, srv, "demo")
	if a.gatewayExecChannel(h) {
		t.Fatal("a gateway without exec reports it")
	}
	id := connectMCPTest(t, a, h)
	defer func() { a.stopMCP(); a.waitMCP() }()
	raw, _ := json.Marshal(map[string]string{"session_id": id, "command": "echo hello"})
	text, err := a.mcpRun(context.Background(), raw, audit.New(a.p.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		ExitCode int    `json:"exit_code"`
		Output   string `json:"output"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode != 0 || !strings.Contains(out.Output, "hello") {
		t.Fatalf("run_command over shell: %+v", out)
	}
}
