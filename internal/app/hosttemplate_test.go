package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/hostlist"
	"github.com/lvbibir/opswright/locales"
)

// TestImportTemplate: the template is a list the import reads, in either
// language, holding one row for each of the four ways a host logs in.
func TestImportTemplate(t *testing.T) {
	for _, m := range []locales.Messages{locales.In("en"), locales.In("zh-Hans")} {
		data := importTemplate(m)
		text := string(data)
		if !strings.HasPrefix(text, "\ufeff") {
			t.Fatalf("no byte order mark: %q", data[:min(len(data), 12)])
		}
		if !strings.Contains(text, "\r\n") {
			t.Fatal("the lines do not end CR LF")
		}
		// A comment holds none of the separators a table is split on, nor
		// a quote: a spreadsheet would split or quote it, and the import
		// would then read it as hosts.
		comments := 0
		var header string
		for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\r\n") {
			switch {
			case strings.HasPrefix(line, "#"):
				comments++
				if strings.ContainsAny(line, ",;\t\"") {
					t.Errorf("a comment a table would split: %q", line)
				}
			case line != "" && header == "":
				header = line
			}
		}
		if comments != 5 {
			t.Errorf("comments %d, want what the list is and one for each of the four rows", comments)
		}
		// It names every column the import reads, and no other.
		want := append(append([]string(nil), exportColumns...), exportSecretColumns...)
		got := strings.Split(header, ",")
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("columns %q, want %q", got, want)
		}
		rows, err := hostlist.Parse(data)
		if err != nil {
			t.Fatalf("the template is not a list the import reads: %v", err)
		}
		if len(rows) != 4 {
			t.Fatalf("rows %d, want the four ways a host logs in", len(rows))
		}
		for i, r := range rows {
			if !r.OK() {
				t.Errorf("row %d cannot be saved: %+v", i, r.Issues)
			}
		}
		// root with its own password.
		if r := rows[0]; r.User != "root" || string(r.Password) != "root-password" || r.Su || r.Gateway != "" || r.Credential != "" {
			t.Errorf("row 1 %+v", r)
		}
		// sysadm with its password, becoming root with the root password.
		if r := rows[1]; r.User != "sysadm" || string(r.Password) != "sysadm-password" || !r.Su ||
			string(r.SuPassword) != "root-password" || r.Gateway != "" || r.Credential != "" {
			t.Errorf("row 2 %+v", r)
		}
		// The same through a gateway saved here.
		if r := rows[2]; r.User != "sysadm" || string(r.Password) != "sysadm-password" || !r.Su ||
			string(r.SuPassword) != "root-password" || r.Gateway != "bastion" || r.Credential != "" {
			t.Errorf("row 3 %+v", r)
		}
		// sysadm with a key credential saved here, becoming root with the
		// root password, and no password of its own.
		if r := rows[3]; r.User != "sysadm" || len(r.Password) != 0 || r.Credential != "sysadm-key" || !r.Su ||
			string(r.SuPassword) != "root-password" || r.Gateway != "" {
			t.Errorf("row 4 %+v", r)
		}
	}
}

// templateSheet is an app whose import sheet is open, saving where the
// dialog says.
func templateSheet(t *testing.T) (*App, *ui.Tester, *hostImport) {
	t.Helper()
	a, tt := newTestApp(t)
	a.openImport()
	return a, tt, a.imp
}

// TestDownloadImportTemplate: the template goes where the user chooses, a
// cancelled or failed save leaves the sheet as it was, one dialog is opened
// at a time, and a sheet closed meanwhile is left alone.
func TestDownloadImportTemplate(t *testing.T) {
	const name = "Opswright-hosts-template.csv"

	t.Run("saved", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		dir := t.TempDir()
		a.p.SaveFile = func(title, path string) (string, error) { return filepath.Join(dir, filepath.Base(path)), nil }
		a.downloadImportTemplate(en)
		if !f.saving {
			t.Fatal("the sheet is not busy while the dialog is open")
		}
		waitFor(t, tt, "the template to be written", func() bool { return !f.saving })
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want := importTemplate(en)
		if !bytes.Equal(got, want) {
			t.Fatalf("wrote %q", got)
		}
		if f.err != "" || f.tplErr != "" {
			t.Fatalf("err %q, template err %q", f.err, f.tplErr)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		dir := t.TempDir()
		a.p.SaveFile = func(title, path string) (string, error) { return "", nil }
		a.downloadImportTemplate(en)
		waitFor(t, tt, "the dialog to close", func() bool { return !f.saving })
		if f.err != "" || f.tplErr != "" {
			t.Fatalf("err %q, template err %q", f.err, f.tplErr)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("a cancelled save wrote %v", entries)
		}
	})

	t.Run("dialog failed", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		a.p.SaveFile = func(title, path string) (string, error) { return "", errors.New("no dialog") }
		a.downloadImportTemplate(en)
		waitFor(t, tt, "the failure", func() bool { return !f.saving })
		if f.tplErr != en.ImportTemplateFailed("no dialog") {
			t.Fatalf("template err %q", f.tplErr)
		}
	})

	t.Run("write failed", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		dir := t.TempDir()
		// The directory the file is to go in is a file: it cannot be made.
		if err := os.WriteFile(filepath.Join(dir, "taken"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		a.p.SaveFile = func(title, path string) (string, error) {
			return filepath.Join(dir, "taken", name), nil
		}
		a.downloadImportTemplate(en)
		waitFor(t, tt, "the failure", func() bool { return !f.saving })
		if f.tplErr == "" || !strings.HasPrefix(f.tplErr, en.ImportTemplateFailed("")) {
			t.Fatalf("template err %q", f.tplErr)
		}
	})

	t.Run("keeps what the list said", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		f.err = en.ImportNotCSV()
		a.p.SaveFile = func(title, path string) (string, error) { return "", nil }
		a.downloadImportTemplate(en)
		waitFor(t, tt, "the dialog to close", func() bool { return !f.saving })
		if f.err != en.ImportNotCSV() {
			t.Fatalf("downloading a template answered the list: %q", f.err)
		}
	})

	t.Run("one dialog at a time", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		var picks, saves atomic.Int32
		a.p.PickFile = func(string) (string, error) { picks.Add(1); return "", nil }
		a.p.SaveFile = func(title, path string) (string, error) { saves.Add(1); return "", nil }
		// A second click while the file dialog is open does nothing.
		a.pickImportFile(en)
		a.downloadImportTemplate(en)
		waitFor(t, tt, "the file dialog to close", func() bool { return !f.picking })
		if picks.Load() != 1 || saves.Load() != 0 {
			t.Fatalf("picks %d, saves %d", picks.Load(), saves.Load())
		}
		// Nor the other way round.
		a.downloadImportTemplate(en)
		a.pickImportFile(en)
		waitFor(t, tt, "the save dialog to close", func() bool { return !f.saving })
		if picks.Load() != 1 || saves.Load() != 1 {
			t.Fatalf("picks %d, saves %d", picks.Load(), saves.Load())
		}
	})

	t.Run("sheet closed", func(t *testing.T) {
		a, tt, f := templateSheet(t)
		dir := t.TempDir()
		a.p.SaveFile = func(title, path string) (string, error) { return filepath.Join(dir, filepath.Base(path)), nil }
		a.downloadImportTemplate(en)
		// The user closes the sheet while the dialog is open.
		a.importing, a.imp = false, nil
		waitFor(t, tt, "the template to be written", func() bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		})
		tt.Frame()
		if a.imp != nil || a.importing {
			t.Fatal("the closed sheet came back")
		}
		if f.err != "" || f.tplErr != "" {
			t.Fatalf("the closed sheet was told %q, %q", f.err, f.tplErr)
		}
	})
}
