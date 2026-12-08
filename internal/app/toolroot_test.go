package app

import (
	"testing"

	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
)

// TestToolElevates: the panels read a host as root only when its
// terminals become root, its login user is not root already, a su password
// is saved for it, and its connection may run commands of its own.
func TestToolElevates(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", User: "demo", Auth: assets.AuthAsk, TerminalSu: true})
	if err != nil {
		t.Fatal(err)
	}
	if a.toolElevates(h) {
		t.Fatal("no password saved, yet the panels elevate")
	}
	if err := a.kc.Set(keychain.HostElevate(h.ID), []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	// The app's own writes forget what it remembers; one made here has
	// to say so itself.
	a.forgetToolElevates()
	if !a.toolElevates(h) {
		t.Fatal("a host set to elevate with a password saved does not")
	}
	// The files panes open the server's SFTP as root as well, unless the
	// host reaches its files with scp.
	if !a.sftpElevates(h) {
		t.Fatal("the files panes do not elevate")
	}
	h.FileProtocol = assets.FileSCP
	if a.sftpElevates(h) {
		t.Fatal("a host whose files move with scp elevates them")
	}
	h.FileProtocol = assets.FileAuto

	// A password written through the app's own transaction is seen at
	// once, without waiting for what is remembered to go stale.
	txh, err := a.store.Add(assets.Host{Name: "db", Address: "10.0.0.2", User: "demo", Auth: assets.AuthAsk, TerminalSu: true})
	if err != nil {
		t.Fatal(err)
	}
	if a.toolElevates(txh) {
		t.Fatal("no password saved, yet the panels elevate")
	}
	if err := a.newSecretTx().set(keychain.HostElevate(txh.ID), []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	if !a.toolElevates(txh) {
		t.Fatal("a password saved through the app is not seen at once")
	}

	h.TerminalSu = false
	if a.toolElevates(h) {
		t.Error("a host not set to elevate did")
	}
	h.TerminalSu = true
	h.User = "root"
	if a.toolElevates(h) {
		t.Error("a host whose login user is root elevates")
	}
	h.User = "demo"
	h.Protocol = assets.ProtoTelnet
	if a.toolElevates(h) {
		t.Error("a host that is not SSH elevates")
	}
	h.Protocol = assets.ProtoSSH

	// A routed gateway that serves the terminal and nothing else allows
	// no exec channel: no panel command runs on the host at all.
	cr, err := a.Store().SaveCredential(assets.Credential{Name: "bastion-cred", Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := a.Store().SaveGateway(assets.Gateway{Name: "bastion", Address: "10.0.0.9", User: "demo", CredentialID: cr.ID})
	if err != nil {
		t.Fatal(err)
	}
	h.GatewayID = gw.ID
	if a.toolElevates(h) {
		t.Error("a gateway without an exec channel elevates")
	}
}

// TestToolRunner: the monitor has a root shell of its own, the usage panel
// and Docker share another, and once su has failed on a host's connection
// the panels read it as the login user, without asking again.
func TestToolRunner(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", User: "demo", Auth: assets.AuthAsk, TerminalSu: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.HostElevate(h.ID), []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	a.forgetToolElevates()
	cn := &conn{id: 1, host: h}
	stream := a.toolRunner(h, cn, true)
	shared := a.toolRunner(h, cn, false)
	if stream == nil || shared == nil || stream == shared {
		t.Fatalf("monitor %v, shared %v", stream, shared)
	}
	if !stream.Same(a.toolRunner(h, cn, true)) {
		t.Error("the monitor's shell is not the same one again")
	}
	if shared.Same(stream) {
		t.Error("the monitor's shell is the shared one")
	}
	other, err := a.store.Add(assets.Host{Name: "db", Address: "10.0.0.2", User: "demo", Auth: assets.AuthAsk, TerminalSu: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.HostElevate(other.ID), []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	a.forgetToolElevates()
	if r := a.toolRunner(other, &conn{id: 2, host: other}, false); r == nil || r.Same(shared) {
		t.Error("another host shares this one's shell")
	}
	// su could not make a shell root: nothing is asked again.
	a.roots[a.poolKey(h)].fail()
	if a.toolRunner(h, cn, false) != nil || a.toolRunner(h, cn, true) != nil {
		t.Fatal("a host whose su failed is still read as root")
	}

	// The shells of a host no terminal is connected to are closed.
	if a.toolRunner(other, &conn{id: 2, host: other}, false) == nil {
		t.Fatal("no root shell for another host")
	}
	a.pruneToolRoots()
	if len(a.roots) != 0 {
		t.Fatalf("roots left %d", len(a.roots))
	}
}
