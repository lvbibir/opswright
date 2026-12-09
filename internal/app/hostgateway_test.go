package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/locales"
)

// TestGatewayCredentialsForAgent: an agent's connection reads the gateway's
// saved secret and logs in as the gateway's own account, never as the user
// its credential names; a credential that must be typed each run is refused.
func TestGatewayCredentialsForAgent(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.store.SaveCredential(assets.Credential{Name: "jump", Kind: assets.CredPassword, User: "credential-user"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.Cred(cr.ID, keychain.Password), []byte("jump-secret")); err != nil {
		t.Fatal(err)
	}
	gw, err := a.store.SaveGateway(assets.Gateway{Name: "bastion", Address: "b.example", User: "jump", CredentialID: cr.ID, DirectTCPIP: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.gatewayCredentials(nil, gw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != "jump-secret" || got.User != "" {
		t.Fatalf("credentials %+v", got)
	}
	// A credential asked for each run has nothing saved to read: an agent
	// is refused rather than asked.
	ask, err := a.store.SaveCredential(assets.Credential{Name: "ask", Kind: assets.CredPassword, AskPassphrase: true})
	if err != nil {
		t.Fatal(err)
	}
	gw.CredentialID = ask.ID
	if _, err := a.gatewayCredentials(nil, gw); !errors.Is(err, errMCPNeedsInput) {
		t.Fatalf("a credential to type each run: %v", err)
	}
}

// TestHostGatewaySaved: the editor keeps the gateway a host is reached
// through, and clearing it connects directly.
func TestHostGatewaySaved(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.store.SaveCredential(assets.Credential{Name: "pw", Kind: assets.CredPassword})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := a.store.SaveGateway(assets.Gateway{Name: "bastion", Address: "b.example", User: "me", CredentialID: cr.ID})
	if err != nil {
		t.Fatal(err)
	}
	m := locales.In("en")
	a.openEditor(nil)
	a.form.name, a.form.address, a.form.user = "target", "10.0.0.9", "root"
	a.form.gateway = gw.ID
	if !a.SaveForm(m) {
		t.Fatalf("save failed: %s", a.form.err)
	}
	got, ok := a.store.Get(a.selected)
	if !ok || got.GatewayID != gw.ID {
		t.Fatalf("saved gateway %+v", got)
	}
	a.openEditor(&got)
	if a.form.gateway != gw.ID {
		t.Fatalf("reopened gateway %q", a.form.gateway)
	}
	a.form.gateway = ""
	if !a.SaveForm(m) {
		t.Fatalf("save failed: %s", a.form.err)
	}
	if got, _ := a.store.Get(got.ID); got.GatewayID != "" {
		t.Fatalf("cleared gateway %+v", got)
	}
}

// TestGatewayFormSave: the gateway sheet saves its address, account,
// credential and capabilities, and the note names them.
func TestGatewayFormSave(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.store.SaveCredential(assets.Credential{Name: "pw", Kind: assets.CredPassword})
	if err != nil {
		t.Fatal(err)
	}
	m := locales.In("en")
	a.openGatewayForm(nil)
	f := a.gatewayForm
	f.name, f.address, f.port, f.user, f.cred = "bastion", "10.0.0.1", "2222", "me", cr.ID
	if !a.SaveGatewayForm(m) {
		t.Fatalf("save failed: %s", f.err)
	}
	gs := a.store.Gateways()
	if len(gs) != 1 || gs[0].Port != 2222 || gs[0].DirectTCPIP || gs[0].User != "me" || gs[0].CredentialID == "" {
		t.Fatalf("saved %+v", gs)
	}
	// A routed gateway declares exec and sftp; the note names them.
	a.openGatewayForm(&gs[0])
	a.gatewayForm.exec = true
	if !a.SaveGatewayForm(m) {
		t.Fatal("second save failed")
	}
	got, _ := a.store.Gateway(gs[0].ID)
	if !got.Exec || got.SFTP || !strings.Contains(gatewayNote(m, got), "exec") {
		t.Fatalf("capabilities %+v", got)
	}
}

// TestNewCredentialFromGatewayForm: the gateway sheet's "New credential…"
// opens the credential sheet and comes back with it chosen, keeping what
// was typed; a credential that cannot be saved, and cancelling, come back
// too.
func TestNewCredentialFromGatewayForm(t *testing.T) {
	a, tt := newTestApp(t)
	m := locales.In("en")
	a.openGatewayForm(nil)
	tt.Frame()
	f := a.gatewayForm
	f.name, f.address, f.user = "bastion", "10.0.0.1", "me"
	// Without a credential to choose, a button opens the credential sheet.
	mustClick(t, tt, m.NewCredentialChoice())
	tt.Frame()
	if cf := a.credForm; cf == nil || cf.gw != f || !a.credEditing || a.gatewayEditing || a.gatewayForm != f {
		t.Fatalf("credential sheet not shown: gateway %v, credential %v", a.gatewayEditing, a.credEditing)
	}
	// A credential that cannot be saved leaves the gateway sheet behind it.
	mustClick(t, tt, "Save")
	tt.Frame()
	if cf := a.credForm; cf == nil || !a.credEditing || a.gatewayEditing || a.gatewayForm != f {
		t.Fatalf("a nameless credential closed a sheet: gateway %v, credential %v", a.gatewayEditing, a.credEditing)
	}
	a.credForm.name, a.credForm.password = "ops", "s3cret"
	mustClick(t, tt, "Save")
	tt.Frame()
	crs := a.store.Credentials()
	if len(crs) != 1 || !a.gatewayEditing || a.gatewayForm != f || f.cred != crs[0].ID {
		t.Fatalf("gateway sheet back: %v, credential %q of %+v", a.gatewayEditing, f.cred, crs)
	}
	if f.name != "bastion" || f.address != "10.0.0.1" || f.user != "me" {
		t.Fatalf("typed fields lost: %+v", f)
	}
	mustClick(t, tt, "Save")
	if gs := a.store.Gateways(); len(gs) != 1 || gs[0].CredentialID != crs[0].ID {
		t.Fatalf("gateways %+v", gs)
	}
	// With credentials saved, the select still picks one of them.
	other, err := a.store.SaveCredential(assets.Credential{Name: "other", Kind: assets.CredPassword})
	if err != nil {
		t.Fatal(err)
	}
	a.openGatewayForm(nil)
	tt.Frame()
	f = a.gatewayForm
	mustClick(t, tt, crs[0].Name)
	tt.Frame()
	mustClick(t, tt, other.Name)
	tt.Frame()
	if f.cred != other.ID || a.credEditing || !a.gatewayEditing {
		t.Fatalf("picked credential %q: gateway %v, credential %v", f.cred, a.gatewayEditing, a.credEditing)
	}
	// Its last choice opens the credential sheet.
	mustClick(t, tt, other.Name)
	tt.Frame()
	mustClick(t, tt, m.NewCredentialChoice())
	tt.Frame()
	if cf := a.credForm; cf == nil || cf.gw != f || !a.credEditing || a.gatewayEditing || a.gatewayForm != f {
		t.Fatalf("credential sheet not shown from the select: gateway %v, credential %v", a.gatewayEditing, a.credEditing)
	}
	// Cancel from the credential sheet returns to the gateway sheet, with
	// the credential picked and what was typed still there.
	f.note = "keep me"
	mustClick(t, tt, "Cancel")
	tt.Frame()
	if !a.gatewayEditing || a.gatewayForm != f || f.cred != other.ID || f.note != "keep me" {
		t.Errorf("cancel lost the gateway sheet: %v, %+v", a.gatewayEditing, f)
	}
}
