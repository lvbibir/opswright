package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
)

// importText is a list pasted into the import sheet, parsed.
func importText(t *testing.T, a *App, text string) *hostImport {
	t.Helper()
	a.openImport()
	a.imp.text = text
	a.parseImport(en)
	if a.imp.err != "" {
		t.Fatalf("parse: %q", a.imp.err)
	}
	return a.imp
}

// TestImportHosts: a pasted list becomes hosts, their passwords and their
// su passwords, in the encrypted store.
func TestImportHosts(t *testing.T) {
	a, _ := newTestApp(t)
	if err := a.store.AddGroup("prod"); err != nil {
		t.Fatal(err)
	}
	groups := a.store.Groups()
	importText(t, a, "host,port,user,password,title,group,su,supassword\n"+
		"192.168.1.10,2222,root,s3cret,web-01,prod,1,rootpw\n"+
		"10.0.0.5,,admin,,,,\n")
	a.Import(en)
	if a.importing || a.imp != nil {
		t.Fatalf("the sheet stayed open: %+v", a.imp)
	}
	hosts := a.store.List()
	if len(hosts) != 2 {
		t.Fatalf("hosts %+v", hosts)
	}
	var web, db assets.Host
	for _, h := range hosts {
		if h.Name == "web-01" {
			web = h
		}
		if h.Address == "10.0.0.5" {
			db = h
		}
	}
	if web.ID == "" || web.Address != "192.168.1.10" || web.Port != 2222 || web.User != "root" ||
		web.Group != "prod" || web.Auth != assets.AuthPassword || !web.TerminalSu {
		t.Fatalf("web %+v", web)
	}
	if v, err := a.kc.Get(keychain.Host(web.ID, keychain.Password)); err != nil || string(v) != "s3cret" {
		t.Fatalf("password %q %v", v, err)
	}
	if v, err := a.kc.Get(keychain.HostElevate(web.ID)); err != nil || string(v) != "rootpw" {
		t.Fatalf("su password %q %v", v, err)
	}
	if db.ID == "" || db.Name != "" || db.Address != "10.0.0.5" || db.User != "admin" || db.Port != 22 ||
		db.Auth != assets.AuthAsk || db.TerminalSu {
		t.Fatalf("db %+v", db)
	}
	if _, err := a.kc.Get(keychain.HostElevate(db.ID)); err == nil {
		t.Error("a host that does not elevate has a su password")
	}
	noSecrets(t, a.p.DataDir, "s3cret", "rootpw")
	if got := a.store.Groups(); !slices.Equal(got, groups) {
		t.Fatalf("the groups became %q, were %q", got, groups)
	}

	// The list is read again as a CSV table.
	b, _ := newTestApp(t)
	importText(t, b, "host,port,user,password,title,group,su,supassword\n10.0.0.7,22,root,pw,edge,dmz,1,rpw\n")
	b.Import(en)
	hosts = b.store.List()
	if len(hosts) != 1 || hosts[0].Name != "edge" || hosts[0].Group != "dmz" || !hosts[0].TerminalSu {
		t.Fatalf("csv hosts %+v", hosts)
	}
	if v, err := b.kc.Get(keychain.HostElevate(hosts[0].ID)); err != nil || string(v) != "rpw" {
		t.Fatalf("csv su password %q %v", v, err)
	}
}

// TestImportConflicts: a row a saved host already answers for is skipped,
// or overwrites it, or is added beside it, as the preview says.
func TestImportConflicts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action func(m []string) string
		want   int
		// wantAuth is what the saved host logs in with afterwards.
		wantAuth assets.AuthMethod
		wantName string
	}{
		{name: "skip", action: func(m []string) string { return m[0] }, want: 1, wantAuth: assets.AuthPassword, wantName: "web"},
		{name: "overwrite", action: func(m []string) string { return m[1] }, want: 1, wantAuth: assets.AuthPassword, wantName: "web"},
		{name: "keep both", action: func(m []string) string { return m[2] }, want: 2, wantAuth: assets.AuthPassword, wantName: "web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newTestApp(t)
			old, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 22, User: "root",
				Auth: assets.AuthPassword, CwdFollow: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := a.kc.Set(keychain.Host(old.ID, keychain.Password), []byte("oldpw")); err != nil {
				t.Fatal(err)
			}
			f := importText(t, a, "host,user,password,title\n10.0.0.1,root,newpw,web-01\n")
			if f.rows[0].conflict != old.ID {
				t.Fatalf("conflict %+v", f.rows[0])
			}
			actions := importActions(en)
			f.rows[0].action = tc.action(actions)
			a.Import(en)
			hosts := a.store.List()
			if len(hosts) != tc.want {
				t.Fatalf("hosts %+v", hosts)
			}
			kept, _ := a.store.Get(old.ID)
			if kept.Auth != tc.wantAuth {
				t.Fatalf("kept %+v", kept)
			}
			switch tc.name {
			case "skip":
				if v, _ := a.kc.Get(keychain.Host(old.ID, keychain.Password)); string(v) != "oldpw" {
					t.Fatalf("skipped row wrote %q", v)
				}
			case "overwrite":
				if v, _ := a.kc.Get(keychain.Host(old.ID, keychain.Password)); string(v) != "newpw" {
					t.Fatalf("overwrite wrote %q", v)
				}
				if kept.Name != "web-01" {
					t.Fatalf("overwrite name %q", kept.Name)
				}
			case "keep both":
				if v, _ := a.kc.Get(keychain.Host(old.ID, keychain.Password)); string(v) != "oldpw" {
					t.Fatalf("the saved host changed: %q", v)
				}
				var added assets.Host
				for _, h := range hosts {
					if h.ID != old.ID {
						added = h
					}
				}
				if added.Name != "web-01" || added.Auth != assets.AuthPassword {
					t.Fatalf("added %+v", added)
				}
			}
		})
	}
}

// TestImportOverwriteClearsSecrets: overwriting a host whose terminals no
// longer elevate, or which no longer logs in with a password, leaves
// nothing of the kind behind.
func TestImportOverwriteClearsSecrets(t *testing.T) {
	a, _ := newTestApp(t)
	old, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 22, User: "root",
		Auth: assets.AuthPassword, TerminalSu: true, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	pw, su := keychain.Host(old.ID, keychain.Password), keychain.HostElevate(old.ID)
	if err := a.kc.Set(pw, []byte("oldpw")); err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(su, []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	f := importText(t, a, "host,user,title\n10.0.0.1,root,web\n")
	f.rows[0].action = importActions(en)[1]
	a.Import(en)
	if a.kc.Has(pw) || a.kc.Has(su) {
		t.Fatal("overwriting kept the secrets of the old login")
	}
	kept, _ := a.store.Get(old.ID)
	if kept.Auth != assets.AuthAsk || kept.TerminalSu {
		t.Fatalf("kept %+v", kept)
	}
}

// TestImportInvalidRows: a row the list could not say enough about is not
// imported, and says why.
func TestImportInvalidRows(t *testing.T) {
	a, _ := newTestApp(t)
	f := importText(t, a, "host,port,weird\n"+
		"10.0.0.1,,1\n"+
		"10.0.0.2,99999,\n"+
		",22,\n")
	if len(f.rows) != 3 {
		t.Fatalf("rows %d", len(f.rows))
	}
	for i, r := range f.rows {
		if r.pick {
			t.Errorf("row %d starts picked: %+v", i, r)
		}
		if importIssueText(en, r.row) == "" {
			t.Errorf("row %d has no reason: %+v", i, r.row)
		}
	}
	if n, _, out := a.importCounts(en, f); n != 0 || out != 3 {
		t.Fatalf("counts %d %d", n, out)
	}
	a.Import(en)
	if len(a.store.List()) != 0 {
		t.Fatal("invalid rows were saved")
	}
}

// TestImportRejectsTextList: only a CSV table is read, so a list of
// key=value fields is refused, says so, and saves nothing.
func TestImportRejectsTextList(t *testing.T) {
	for _, text := range []string{
		"host=10.0.0.1 port=22 user=root password=s3cret\n",
		"port,user\n22,root\n",
	} {
		a, _ := newTestApp(t)
		a.openImport()
		a.imp.text = text
		a.parseImport(en)
		if a.imp.err != en.ImportNotCSV() || a.imp.rows != nil {
			t.Fatalf("%q: err %q, rows %+v", text, a.imp.err, a.imp.rows)
		}
		a.Import(en)
		if len(a.store.List()) != 0 {
			t.Fatalf("%q: a list that is not a CSV was imported", text)
		}
		noSecrets(t, a.p.DataDir, "s3cret")
	}
}

// TestImportSuWithoutPassword: a host set to become root without a
// password is still imported: it elevates once the editor has one.
func TestImportSuWithoutPassword(t *testing.T) {
	a, _ := newTestApp(t)
	f := importText(t, a, "host,user,su,suprompt\n10.0.0.1,root,1,Password:\n")
	if n, _, out := a.importCounts(en, f); n != 1 || out != 0 {
		t.Fatalf("counts %d %d", n, out)
	}
	a.Import(en)
	hosts := a.store.List()
	if len(hosts) != 1 || !hosts[0].TerminalSu || hosts[0].TerminalSuPrompt != "Password:" {
		t.Fatalf("hosts %+v", hosts)
	}
	if a.kc.Has(keychain.HostElevate(hosts[0].ID)) {
		t.Fatal("a su password was written without one being given")
	}
	if a.elevateOptions(hosts[0]) != nil {
		t.Fatal("a host without a password elevates")
	}
}

// TestImportOverwriteKeepsGateway: overwriting a host with a row that
// names no gateway keeps the one it uses, rather than sending its
// terminals straight at the server.
func TestImportOverwriteKeepsGateway(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.Store().SaveCredential(assets.Credential{Name: "bastion-cred", Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := a.Store().SaveGateway(assets.Gateway{Name: "bastion", Address: "10.0.0.9", User: "demo", CredentialID: cr.ID, DirectTCPIP: true})
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 22, User: "root",
		Auth: assets.AuthAsk, GatewayID: gw.ID, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	f := importText(t, a, "host,user,title\n10.0.0.1,root,web-01\n")
	f.rows[0].action = importActions(en)[1]
	a.Import(en)
	kept, _ := a.store.Get(h.ID)
	if kept.GatewayID != gw.ID {
		t.Fatalf("the gateway was dropped: %+v", kept)
	}
	// Naming one puts it there, by name or address.
	f = importText(t, a, "host,user,title,gateway\n10.0.0.1,root,web-01,10.0.0.9\n")
	f.rows[0].action = importActions(en)[1]
	a.Import(en)
	if kept, _ = a.store.Get(h.ID); kept.GatewayID != gw.ID {
		t.Fatalf("the gateway was not set: %+v", kept)
	}
}

// TestImportRoundTripUpdates: a list exported here, given the passwords it
// was missing and read back, updates the hosts it came from rather than
// only being skipped, once the sheet's one choice for rows already saved
// says so.
func TestImportRoundTripUpdates(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 22, User: "root",
		Group: "prod", Auth: assets.AuthAsk, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.exportCSV(&hostExportForm{hosts: []assets.Host{h}})
	if err != nil {
		t.Fatal(err)
	}
	// What the user does to it: give it a password, and a su password.
	list := strings.Replace(string(out), "host,port,user,credential,title,group,gateway,su,suprompt,supassword\r\n",
		"host,port,user,credential,title,group,gateway,su,suprompt,supassword,password\r\n", 1)
	list = strings.Replace(list, "10.0.0.1,22,root,,web,prod,,,,\r\n", "10.0.0.1,22,root,,web,prod,,1,,rootpw,s3cret\r\n", 1)
	if !strings.Contains(list, "rootpw,s3cret") {
		t.Fatalf("the edited list is not what was meant: %q", list)
	}
	f := importText(t, a, list)
	if f.rows[0].conflict != h.ID {
		t.Fatalf("no conflict: %+v", f.rows[0])
	}
	// By default it is skipped, and the import says so rather than closing
	// on an empty import.
	if n, existing, out := a.importCounts(en, f); n != 0 || existing != 1 || out != 1 {
		t.Fatalf("counts %d %d %d", n, existing, out)
	}
	a.Import(en)
	kept, _ := a.store.Get(h.ID)
	if kept.Auth != assets.AuthAsk || a.kc.Has(keychain.Host(h.ID, keychain.Password)) {
		t.Fatalf("skipped row changed the host: %+v", kept)
	}
	if !a.importing {
		t.Fatal("a skipped import closed the sheet")
	}
	// One choice for every row already saved turns them into updates.
	if f.action != importActions(en)[0] {
		t.Fatalf("the one choice starts at %q", f.action)
	}
	f.action = importActions(en)[1]
	importEvery(f, f.action)
	a.Import(en)
	if a.importing || a.imp != nil {
		t.Fatal("the sheet stayed open")
	}
	hosts := a.store.List()
	if len(hosts) != 1 {
		t.Fatalf("hosts %+v", hosts)
	}
	kept, _ = a.store.Get(h.ID)
	if kept.Name != "web" || kept.Group != "prod" || kept.Auth != assets.AuthPassword || !kept.TerminalSu {
		t.Fatalf("updated %+v", kept)
	}
	if v, err := a.kc.Get(keychain.Host(h.ID, keychain.Password)); err != nil || string(v) != "s3cret" {
		t.Fatalf("password %q %v", v, err)
	}
	if v, err := a.kc.Get(keychain.HostElevate(h.ID)); err != nil || string(v) != "rootpw" {
		t.Fatalf("su password %q %v", v, err)
	}
	noSecrets(t, a.p.DataDir, "s3cret", "rootpw")
}

// TestImportNeedsUnlock: a list holding passwords is not imported into a
// locked store, and says so.
func TestImportNeedsUnlock(t *testing.T) {
	a, tt, _ := newLockedTestApp(t)
	setMasterPassword(t, a, tt, "correct horse")
	a.LockApp()
	f := importText(t, a, "host,user,password\n10.0.0.1,root,s3cret\n")
	if f.rows[0].conflict != "" {
		t.Fatalf("conflict %+v", f.rows[0])
	}
	a.Import(en)
	if f.err != en.ImportNeedsUnlock() {
		t.Fatalf("err %q", f.err)
	}
	if len(a.store.List()) != 0 {
		t.Fatal("a locked store imported a password")
	}
	// A list without secrets goes in with nothing unlocked.
	f.text = "host,user\n10.0.0.2,demo\n"
	a.parseImport(en)
	a.Import(en)
	if len(a.store.List()) != 1 {
		t.Fatalf("hosts %+v", a.store.List())
	}
	// And so does one that logs in with a saved credential: it writes no
	// secret of its own.
	cr, err := a.Store().SaveCredential(assets.Credential{Name: "prod-key", Kind: assets.CredKey})
	if err != nil {
		t.Fatal(err)
	}
	f = importText(t, a, "host,user,credential\n10.0.0.3,demo,prod-key\n")
	if !f.rows[0].pick || f.rows[0].cred != cr.ID {
		t.Fatalf("row %+v", f.rows[0])
	}
	a.Import(en)
	if f.err != "" || len(a.store.List()) != 2 {
		t.Fatalf("err %q, hosts %+v", f.err, a.store.List())
	}
}

// TestExportCSV: the chosen hosts become a CSV host list, the same one
// the import reads, with the passwords in it only when they were asked
// for, a byte order mark a spreadsheet reads and the gateway a host is
// reached through.
func TestExportCSV(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.Store().SaveCredential(assets.Credential{Name: "bastion-cred", Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := a.Store().SaveGateway(assets.Gateway{Name: "bastion", Address: "10.0.0.9", User: "demo", CredentialID: cr.ID, DirectTCPIP: true})
	if err != nil {
		t.Fatal(err)
	}
	web, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 2222, User: "root",
		Group: "prod", Auth: assets.AuthPassword, TerminalSu: true, TerminalSuPrompt: "Password:", GatewayID: gw.ID, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.Host(web.ID, keychain.Password), []byte("s3cret")); err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.HostElevate(web.ID), []byte("rootpw")); err != nil {
		t.Fatal(err)
	}
	db, err := a.store.Add(assets.Host{Name: "db", Address: "10.0.0.2", User: "admin", Auth: assets.AuthAgent, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}

	plain, err := a.exportCSV(&hostExportForm{hosts: []assets.Host{web, db}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(plain), "\ufeff") {
		t.Fatalf("no byte order mark: %q", plain[:min(len(plain), 12)])
	}
	if !strings.Contains(string(plain), "\r\n") {
		t.Fatal("the lines do not end CR LF")
	}
	body := strings.TrimPrefix(string(plain), "\ufeff")
	if strings.Contains(body, "s3cret") || strings.Contains(body, "rootpw") || strings.Contains(body, ",password,") {
		t.Fatalf("a file without secrets holds one: %q", body)
	}
	if !strings.Contains(body, "host,port,user,credential,title,group,gateway,su,suprompt,supassword") {
		t.Fatalf("columns %q", body)
	}
	if !strings.Contains(body, "10.0.0.1,2222,root,,web,prod,bastion,1,Password:,") {
		t.Fatalf("web row %q", body)
	}
	if !strings.Contains(body, "10.0.0.2,22,admin,,db,,,,,\r\n") {
		t.Fatalf("db row %q", body)
	}

	with, err := a.exportCSV(&hostExportForm{hosts: []assets.Host{web, db}, secrets: true})
	if err != nil {
		t.Fatal(err)
	}
	body = strings.TrimPrefix(string(with), "\ufeff")
	if !strings.Contains(body, ",s3cret,") || !strings.Contains(body, ",rootpw") {
		t.Fatalf("secrets absent: %q", body)
	}
	// It reads back as the same hosts, the gateway found by its name.
	b, _ := newTestApp(t)
	bcr, err := b.Store().SaveCredential(assets.Credential{Name: "bastion-cred", Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Store().SaveGateway(assets.Gateway{Name: "bastion", Address: "10.0.0.9", User: "demo", CredentialID: bcr.ID}); err != nil {
		t.Fatal(err)
	}
	f := importText(t, b, string(with))
	if n, _, out := b.importCounts(en, f); n != 2 || out != 0 {
		t.Fatalf("counts %d %d (%q)", n, out, b.imp.err)
	}
	b.Import(en)
	hosts := b.store.List()
	if len(hosts) != 2 {
		t.Fatalf("hosts %+v", hosts)
	}
	var back assets.Host
	for _, h := range hosts {
		if h.Name == "web" {
			back = h
		}
	}
	if back.Address != "10.0.0.1" || back.Port != 2222 || back.User != "root" || back.Group != "prod" ||
		back.Auth != assets.AuthPassword || !back.TerminalSu || back.TerminalSuPrompt != "Password:" {
		t.Fatalf("round trip %+v", back)
	}
	here, ok := b.store.Gateway(back.GatewayID)
	if !ok || here.Name != "bastion" {
		t.Fatalf("round trip gateway %q %v", back.GatewayID, ok)
	}
	if v, _ := b.kc.Get(keychain.HostElevate(back.ID)); string(v) != "rootpw" {
		t.Fatalf("round trip su password %q", v)
	}
	for _, h := range hosts {
		if h.Name == "db" && h.GatewayID != "" {
			t.Fatalf("a host without a gateway was given one: %+v", h)
		}
	}
}

// TestImportGateway: a row naming a gateway that is not here is imported
// without one, and says so rather than being refused.
func TestImportGateway(t *testing.T) {
	a, _ := newTestApp(t)
	f := importText(t, a, "host,user,gateway\n10.0.0.1,root,bastion\n")
	if f.rows[0].gateway != "" || !f.rows[0].row.OK() {
		t.Fatalf("row %+v", f.rows[0])
	}
	if n, _, out := a.importCounts(en, f); n != 1 || out != 0 {
		t.Fatalf("counts %d %d", n, out)
	}
	a.Import(en)
	hosts := a.store.List()
	if len(hosts) != 1 || hosts[0].GatewayID != "" {
		t.Fatalf("hosts %+v", hosts)
	}
	// Overwriting it with a row that names no gateway keeps none, and one
	// that names one that is not here keeps the saved one.
	f = importText(t, a, "host,user,title\n10.0.0.1,root,other\n")
	f.rows[0].action = importActions(en)[1]
	a.Import(en)
	for _, h := range a.store.List() {
		if h.GatewayID != "" {
			t.Fatalf("a gateway came from nowhere: %+v", h)
		}
	}

	cr, err := a.Store().SaveCredential(assets.Credential{Name: "bastion-cred", Kind: assets.CredPassword, User: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store().SaveGateway(assets.Gateway{Name: "bastion", Address: "10.0.0.9", User: "demo", CredentialID: cr.ID}); err != nil {
		t.Fatal(err)
	}
	f = importText(t, a, "host,user,gateway\n10.0.0.2,root,BASTION\n")
	if f.rows[0].gateway == "" {
		t.Fatal("a gateway named in another case was not found")
	}
	a.Import(en)
	var got assets.Host
	for _, h := range a.store.List() {
		if h.Address == "10.0.0.2" {
			got = h
		}
	}
	if got.GatewayID == "" {
		t.Fatal("the gateway was not set")
	}
}

// TestImportCredential: a row naming a credential logs in with it and
// keeps no secret of its own; a row naming one this machine does not have
// is not imported until the preview gives it one.
func TestImportCredential(t *testing.T) {
	a, _ := newTestApp(t)
	cr, err := a.Store().SaveCredential(assets.Credential{Name: "prod-key", Kind: assets.CredKey, User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.kc.Set(keychain.Cred(cr.ID, keychain.PrivateKey), []byte("key-material")); err != nil {
		t.Fatal(err)
	}
	// The name is matched whatever its case, and it wins over the
	// password the list brought.
	f := importText(t, a, "host,user,password,credential,title\n10.0.0.1,root,s3cret,PROD-KEY,web\n")
	if f.rows[0].cred != cr.ID || !f.rows[0].pick {
		t.Fatalf("row %+v", f.rows[0])
	}
	a.Import(en)
	hosts := a.store.List()
	if len(hosts) != 1 {
		t.Fatalf("hosts %+v", hosts)
	}
	web := hosts[0]
	if web.Auth != assets.AuthCredential || web.CredentialID != cr.ID || web.User != "root" || web.Name != "web" {
		t.Fatalf("web %+v", web)
	}
	if a.kc.Has(keychain.Host(web.ID, keychain.Password)) {
		t.Fatal("the password in the list was written for a host that logs in with a credential")
	}

	// A credential that is not here: the row waits for one, and none is
	// not a choice for it.
	f = importText(t, a, "host,user,credential\n10.0.0.2,root,other\n")
	if !f.rows[0].needsCred() || f.rows[0].pick {
		t.Fatalf("row %+v", f.rows[0])
	}
	if n, _, out := a.importCounts(en, f); n != 0 || out != 1 {
		t.Fatalf("counts %d %d", n, out)
	}
	if choices := a.importCredChoices(en, f.rows[0]); slices.Contains(choices, en.AuthAsk()) {
		t.Fatalf("a row that must be given a credential may still have none: %q", choices)
	}
	a.Import(en)
	if len(a.store.List()) != 1 || !a.importing {
		t.Fatal("a row without its credential was imported")
	}
	// Giving it one in the preview lets it in.
	f.rows[0].credSel = credLabel(en, cr)
	a.importCredChosen(en, f.rows[0])
	if !f.rows[0].pick || f.rows[0].cred != cr.ID {
		t.Fatalf("row %+v", f.rows[0])
	}
	a.Import(en)
	hosts = a.store.List()
	if len(hosts) != 2 {
		t.Fatalf("hosts %+v", hosts)
	}
	for _, h := range hosts {
		if h.Address == "10.0.0.2" && (h.Auth != assets.AuthCredential || h.CredentialID != cr.ID) {
			t.Fatalf("host %+v", h)
		}
	}
	noSecrets(t, a.p.DataDir, "s3cret", "key-material")
}

// TestImportCredentialByUser: a row that names no credential is given
// the one credential whose user is its own, and none when several answer
// for that user.
func TestImportCredentialByUser(t *testing.T) {
	a, _ := newTestApp(t)
	one, err := a.Store().SaveCredential(assets.Credential{Name: "deploy-key", Kind: assets.CredKey, User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	list := "host,user,password\n10.0.0.1,deploy,\n10.0.0.2,deploy,s3cret\n10.0.0.3,deploy,\n"
	// The one credential whose user is the row's is picked; a row that
	// brings a password of its own is not matched to one.
	f := importText(t, a, list)
	if f.rows[0].cred != one.ID || !f.rows[0].credAuto {
		t.Fatalf("row %+v", f.rows[0])
	}
	if f.rows[1].cred != "" || f.rows[1].credAuto {
		t.Fatalf("row %+v", f.rows[1])
	}
	if f.rows[2].cred != one.ID {
		t.Fatalf("row %+v", f.rows[2])
	}
	// Two credentials answer for the user: none is chosen, and the rows
	// say so rather than being refused.
	if _, err := a.Store().SaveCredential(assets.Credential{Name: "deploy-pw", Kind: assets.CredPassword, User: "deploy"}); err != nil {
		t.Fatal(err)
	}
	f = importText(t, a, list)
	for i, r := range f.rows {
		if r.cred != "" || r.credAuto || !r.pick {
			t.Fatalf("row %d %+v", i, r)
		}
		if i != 1 && r.credMany != 2 {
			t.Fatalf("row %d %+v", i, r)
		}
	}
	a.Import(en)
	hosts := a.store.List()
	if len(hosts) != 3 {
		t.Fatalf("hosts %+v", hosts)
	}
	for _, h := range hosts {
		if h.Address == "10.0.0.2" && h.Auth != assets.AuthPassword {
			t.Fatalf("host %+v", h)
		}
		if h.Address != "10.0.0.2" && h.Auth != assets.AuthAsk {
			t.Fatalf("host %+v", h)
		}
	}
	// A row that says no user is matched to nothing.
	f = importText(t, a, "host\n10.0.0.4\n")
	if f.rows[0].cred != "" {
		t.Fatalf("row %+v", f.rows[0])
	}
}

// TestImportCredentialSheet: choosing to make a credential in a row's
// select opens the credential sheet for that row, which takes the
// credential it saves, and comes back to the import sheet.
func TestImportCredentialSheet(t *testing.T) {
	a, _ := newTestApp(t)
	f := importText(t, a, "host,user,credential\n10.0.0.1,root,prod\n")
	r := f.rows[0]
	r.credSel = en.NewCredentialChoice()
	a.importCredChosen(en, r)
	if a.credForm == nil || a.credForm.row != r || !a.credEditing {
		t.Fatalf("the credential sheet did not open for the row: %+v", a.credForm)
	}
	if r.credSel == en.NewCredentialChoice() {
		t.Fatal("the row was left on the choice that makes a credential")
	}
	a.credForm.name, a.credForm.password = "prod", "hunter2-secret"
	if !a.SaveCredForm(en) {
		t.Fatalf("not saved: %q", a.credForm.err)
	}
	cr := a.Store().Credentials()[0]
	if r.cred != cr.ID || r.credSel != credLabel(en, cr) || !r.pick {
		t.Fatalf("row %+v", r)
	}
	if !a.importing || a.imp != f || a.credForm != nil {
		t.Fatal("the import sheet did not come back")
	}
	a.Import(en)
	hosts := a.store.List()
	if len(hosts) != 1 || hosts[0].Auth != assets.AuthCredential || hosts[0].CredentialID != cr.ID {
		t.Fatalf("hosts %+v", hosts)
	}
	if a.kc.Has(keychain.Host(hosts[0].ID, keychain.Password)) {
		t.Fatal("the host was given a password of its own")
	}
}

// TestExportCredential: a host that logs in with a credential is written
// with that credential's name, and never with its secret; read back
// where the credential is saved, the host logs in with it again.
func TestExportCredential(t *testing.T) {
	a, _ := newTestApp(t)
	cr := addCred(t, a, "prod-pw", "hunter2-secret")
	web, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.1", Port: 22, User: "root",
		Auth: assets.AuthCredential, CredentialID: cr.ID, CwdFollow: true})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.exportCSV(&hostExportForm{hosts: []assets.Host{web}, secrets: true})
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimPrefix(string(out), "\ufeff")
	if !strings.Contains(body, "10.0.0.1,22,root,prod-pw,web,") {
		t.Fatalf("row %q", body)
	}
	if strings.Contains(body, "hunter2-secret") {
		t.Fatalf("the credential's secret is in the file: %q", body)
	}

	b, _ := newTestApp(t)
	addCred(t, b, "prod-pw", "hunter2-secret")
	f := importText(t, b, string(out))
	if f.rows[0].cred == "" || f.rows[0].needsCred() || !f.rows[0].pick {
		t.Fatalf("row %+v", f.rows[0])
	}
	b.Import(en)
	hosts := b.store.List()
	if len(hosts) != 1 || hosts[0].Auth != assets.AuthCredential {
		t.Fatalf("hosts %+v", hosts)
	}
	back, ok := b.Store().Credential(hosts[0].CredentialID)
	if !ok || back.Name != "prod-pw" {
		t.Fatalf("credential %+v %v", back, ok)
	}
}

// TestImportRowGroups: a row's group select offers no group at all, the
// saved groups, and the group its own list names when no saved group
// answers for it; a row that names none is offered nothing more.
func TestImportRowGroups(t *testing.T) {
	a, _ := newTestApp(t)
	if err := a.store.AddGroup("prod"); err != nil {
		t.Fatal(err)
	}
	saved := a.importGroups()
	if !slices.Contains(saved, "prod") {
		t.Fatalf("saved groups %q", saved)
	}
	for _, tc := range []struct {
		name, group string
		// extra is what the row adds to the saved groups.
		extra string
	}{
		{name: "a saved group", group: "prod"},
		{name: "a group of its own", group: "dmz", extra: "dmz"},
		{name: "none", group: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := a.importRowGroups(en, &importRow{group: tc.group})
			// No group is the first choice, then the saved groups.
			if len(got) == 0 || got[0] != en.NoGroup() {
				t.Fatalf("groups %q, want no group first", got)
			}
			want := 1 + len(saved)
			if tc.extra != "" {
				want++
			}
			if len(got) != want {
				t.Fatalf("groups %q, want %d of them", got, want)
			}
			for _, g := range saved {
				if !slices.Contains(got, g) {
					t.Errorf("groups %q lost the saved %q", got, g)
				}
			}
			if tc.extra != "" && !slices.Contains(got, tc.extra) {
				t.Errorf("groups %q lost the row's own %q", got, tc.extra)
			}
			if tc.extra == "" && slices.Contains(got, "") {
				t.Errorf("groups %q offer an empty one", got)
			}
		})
	}
}
