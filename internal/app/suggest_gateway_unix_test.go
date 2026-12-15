//go:build !windows

package app

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/internal/settings"
	"github.com/lvbibir/opswright/internal/sshtest"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// TestCompletionOpensNoChannelsOnRoutedGateway: a gateway that routes and
// allows neither exec nor SFTP gets no extra channel from terminal
// completion: typing a command reads no history over exec, and typing a
// path lists no folder over SFTP. Such requests make a bastion drop the
// connection the terminal shares.
func TestCompletionOpensNoChannelsOnRoutedGateway(t *testing.T) {
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	var execs, sftps atomic.Int32
	srv.Exec = func(ssh.Channel, string) int { execs.Add(1); return 0 }
	ffs := &sshtest.FakeFS{Dirs: map[string][]sshtest.FakeEntry{"/": {{Name: "etc", Dir: true}}}}
	srv.SFTPHandlers = func() sftp.Handlers { sftps.Add(1); return ffs.Handlers() }

	a, tt := newTestApp(t)
	a.settings.TerminalCompletion = settings.CompletionAuto
	h := routedGateway(t, a, srv, "demo")
	if a.gatewayExecChannel(h) || a.gatewaySFTP(h) {
		t.Fatal("a routed gateway without exec or sftp reports either")
	}
	if _, err := a.Connect(h.ID, openAt{}); err != nil {
		t.Fatal(err)
	}
	c := a.focused()
	waitFor(t, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
	waitFor(t, tt, "prompt", func() bool { return strings.Contains(c.s.Term.ScreenText(), "$") })

	tt.Type("cd /")
	waitFor(t, tt, "typed line echoed", func() bool { return strings.Contains(c.s.Term.ScreenText(), "cd /") })
	tt.Frame()

	hs := a.suggests().host(h.ID)
	if hs.reading || !hs.at.IsZero() {
		t.Fatal("history read scheduled on a gateway without exec")
	}
	if a.canListPaths(c) {
		t.Fatal("paths listable through a gateway without sftp")
	}
	a.readSuggestHistory(c, time.Now())
	if hs.reading || !hs.at.IsZero() {
		t.Fatal("history read scheduled on a gateway without exec")
	}
	c.up = time.Now()
	if wait := a.probeCwd(c, time.Now()); wait != 0 {
		t.Fatalf("probeCwd wants a frame again in %v on a gateway without exec", wait)
	}
	time.Sleep(100 * time.Millisecond)
	tt.Frame()
	if n := execs.Load(); n != 0 {
		t.Fatalf("%d exec requests on a gateway without exec", n)
	}
	if n := sftps.Load(); n != 0 {
		t.Fatalf("%d sftp subsystem requests on a gateway without sftp", n)
	}
	if st := c.s.Status(); st.State != session.Connected || st.Connects != 1 {
		t.Fatalf("the session reconnected: state %v connects %d", st.State, st.Connects)
	}
}

// TestCompletionSkipsProbeOnGatewayWithoutExec: a gateway that allows SFTP
// but refuses exec gets no probe shell for a relative path whose folder is
// not known; the path list closes instead of asking the server.
func TestCompletionSkipsProbeOnGatewayWithoutExec(t *testing.T) {
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	var execs, sftps atomic.Int32
	srv.Exec = func(ssh.Channel, string) int { execs.Add(1); return 0 }
	ffs := &sshtest.FakeFS{Dirs: map[string][]sshtest.FakeEntry{"/": nil}}
	srv.SFTPHandlers = func() sftp.Handlers { sftps.Add(1); return ffs.Handlers() }

	a, tt := newTestApp(t)
	a.settings.TerminalCompletion = settings.CompletionAuto
	h := routedGateway(t, a, srv, "demo")
	gw, ok := a.store.Gateway(h.GatewayID)
	if !ok {
		t.Fatal("gateway not found")
	}
	gw.SFTP = true
	if _, err := a.store.SaveGateway(gw); err != nil {
		t.Fatal(err)
	}
	if a.gatewayExecChannel(h) || !a.gatewaySFTP(h) {
		t.Fatal("a routed gateway with only sftp reports otherwise")
	}
	if _, err := a.Connect(h.ID, openAt{}); err != nil {
		t.Fatal(err)
	}
	c := a.focused()
	waitFor(t, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
	waitFor(t, tt, "prompt", func() bool { return strings.Contains(c.s.Term.ScreenText(), "$") })
	if !a.canListPaths(c) {
		t.Fatal("paths not listable through a gateway with sftp")
	}

	tt.Type("cd et")
	waitFor(t, tt, "typed line echoed", func() bool { return strings.Contains(c.s.Term.ScreenText(), "cd et") })
	tt.Frame()
	c.up = time.Now()
	if wait := a.probeCwd(c, time.Now()); wait != 0 {
		t.Fatalf("probeCwd wants a frame again in %v on a gateway without exec", wait)
	}
	time.Sleep(100 * time.Millisecond)
	tt.Frame()
	if n := execs.Load(); n != 0 {
		t.Fatalf("%d exec requests on a gateway without exec", n)
	}
	if n := sftps.Load(); n != 0 {
		t.Fatalf("%d sftp subsystem requests for an unknown relative folder", n)
	}
	if st := c.s.Status(); st.State != session.Connected || st.Connects != 1 {
		t.Fatalf("the session reconnected: state %v connects %d", st.State, st.Connects)
	}
}

// TestOSC7HostnameSkipsExecOnRoutedGateway: a directory report naming a
// host is taken as the server's first reported host on a gateway that
// allows no exec, without asking the server its hostname over exec.
func TestOSC7HostnameSkipsExecOnRoutedGateway(t *testing.T) {
	srv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	var execs atomic.Int32
	srv.Exec = func(ssh.Channel, string) int { execs.Add(1); return 0 }

	a, tt := newTestApp(t)
	h := routedGateway(t, a, srv, "demo")
	if a.gatewayExecChannel(h) {
		t.Fatal("a routed gateway without exec reports one")
	}
	if _, err := a.Connect(h.ID, openAt{}); err != nil {
		t.Fatal(err)
	}
	c := a.focused()
	waitFor(t, tt, "connected", func() bool { return c.s.Status().State == session.Connected })
	waitFor(t, tt, "prompt", func() bool { return strings.Contains(c.s.Term.ScreenText(), "$") })

	c.s.Term.WriteString("\x1b]7;file://web1/srv\x07")
	tt.Frame()
	waitFor(t, tt, "the reported folder followed", func() bool { return c.cwd == "/srv" })
	time.Sleep(100 * time.Millisecond)
	tt.Frame()
	if n := execs.Load(); n != 0 {
		t.Fatalf("%d exec requests on a gateway without exec", n)
	}
}
