package app

import (
	"bytes"
	"encoding/csv"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/settings"
	"github.com/lvbibir/opswright/locales"
)

// templateColumns are the columns of the import template: every key the
// import reads.
var templateColumns = []string{"host", "port", "user", "password", "credential", "title", "group", "gateway", "su", "suprompt", "supassword"}

// templateRows are the four ways a host of the template logs in, as the
// cells under templateColumns: root with its own password; sysadm with its
// password, its terminals becoming root with the root password; the same
// through a gateway saved here; sysadm with a key credential saved here,
// its terminals becoming root with the root password. Nothing here is a
// secret: every password is a placeholder to replace, and the gateway and
// the credential are names of ones the user saves first. The addresses are
// the documentation ones of RFC 5737.
var templateRows = [][]string{
	{"192.0.2.10", "22", "root", "root-password", "", "root-login", "prod", "", "", "", ""},
	{"192.0.2.11", "22", "sysadm", "sysadm-password", "", "sysadm-su", "prod", "", "1", "", "root-password"},
	{"192.0.2.12", "22", "sysadm", "sysadm-password", "", "sysadm-bastion-su", "prod", "bastion", "1", "", "root-password"},
	{"192.0.2.13", "22", "sysadm", "", "sysadm-key", "sysadm-key-su", "prod", "", "1", "", "root-password"},
}

// importTemplate is the CSV host list a user starts from: a comment line
// saying what the list is and what each row shows, then the columns, then
// one row for each of the four ways a host logs in. The import skips lines
// starting with #, so the comments are read as comments. They hold none of
// the separators a table is split on (",", ";" and a tab), because a
// spreadsheet knows no comments: it would split a comment into cells and
// write it back quoted, and the import would then read it as hosts. A byte
// order mark starts the file and its lines end CR LF, so that a spreadsheet
// reads it as UTF-8 whatever the machine's code page is.
func importTemplate(m locales.Messages) []byte {
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	for _, line := range []string{
		m.ImportTemplateHead(),
		m.ImportTemplateRoot(),
		m.ImportTemplateSu(),
		m.ImportTemplateGateway(),
		m.ImportTemplateKey(),
	} {
		// A line break inside a comment would end it early, and what
		// follows would be read as hosts.
		buf.WriteString("# " + strings.NewReplacer("\n", " ", "\r", " ").Replace(line) + "\r\n")
	}
	// Neither writing to a bytes.Buffer nor quoting what is written to it
	// can fail, so there is no error to hand back.
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	_ = w.Write(templateColumns)
	for _, row := range templateRows {
		_ = w.Write(row)
	}
	w.Flush()
	return buf.Bytes()
}

// downloadImportTemplate writes the template where the user chooses. The
// dialog is off the UI thread, as the platform hook is. What it says goes
// in tplErr, the sheet's own line for it, rather than in the list's err:
// downloading a template is no answer to a list that could not be read.
func (a *App) downloadImportTemplate(m locales.Messages) {
	f := a.imp
	if f == nil || f.saving || f.picking || a.p.SaveFile == nil {
		return
	}
	f.tplErr = ""
	data := importTemplate(m)
	title := m.ImportTemplate()
	def := filepath.Join(a.downloadsDir(), "Opswright-hosts-template.csv")
	f.saving = true
	go func() {
		path, err := a.p.SaveFile(title, def)
		if path == "" && err == nil {
			a.post(func() {
				if a.imp == f {
					f.saving = false
				}
			})
			return // cancelled
		}
		if err == nil {
			// The file holds nothing but placeholders, and is the
			// user's to keep.
			err = settings.WriteFileAtomic(path, data, 0o600)
		}
		a.post(func() {
			if a.imp != f {
				return
			}
			f.saving = false
			if err != nil {
				f.tplErr = m.ImportTemplateFailed(err.Error())
				return
			}
			a.toast(func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: m.ImportTemplateDone(path), Type: "success"}
			})
		})
	}()
}
