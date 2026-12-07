// Package hostlist reads a list of hosts to import: a CSV table whose
// header row names its columns with the keys below, one host per row. It
// only reads; the app shows what it found and saves what the user
// chooses.
package hostlist

import (
	"encoding/csv"
	"errors"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/lvbibir/opswright/internal/assets"
)

// The limits a list is read under.
const (
	maxRows  = 10000
	maxBytes = 4 << 20
)

var (
	// ErrEmpty is a list with no host in it.
	ErrEmpty = errors.New("hostlist: no host found")
	// ErrTooLarge is a list over the limits.
	ErrTooLarge = errors.New("hostlist: the list is too large")
	// ErrEncoding is a list that is not UTF-8.
	ErrEncoding = errors.New("hostlist: the list is not UTF-8")
	// ErrNotCSV is a list that is not a CSV table with a header row.
	ErrNotCSV = errors.New("hostlist: the list is not a CSV table")
)

// Example is the format itself, for the text area's placeholder.
const Example = "host,port,user,password,title,group\n" +
	"192.168.1.10,22,root,secret,web-01,prod\n" +
	"10.0.0.5,22,admin,,db-01,prod"

// Issue is what a row, or a cell of it, could not say. Code is one of
// the codes below; Field names the column it is about, "" for the row.
type Issue struct {
	Code  string
	Field string
}

// The codes of an Issue.
const (
	// IssueHost is a row without a host or ip.
	IssueHost = "host"
	// IssuePort is a port that is not a number from 1 to 65535.
	IssuePort = "port"
	// IssueAddress is a host or ip a connection could not use.
	IssueAddress = "address"
	// IssueField is a column the list does not know.
	IssueField = "field"
	// IssueSuPrompt is a password prompt a shell could not be waited on.
	IssueSuPrompt = "suprompt"
	// IssueSuPassword is a password that cannot be typed at a prompt.
	IssueSuPassword = "supassword"
)

// Row is one host of the list.
type Row struct {
	Name, Address, User, Group string
	Port                       int
	Password                   []byte
	// Gateway names the saved gateway the host is reached through, ""
	// for none; the app matches it against the gateways there are.
	Gateway string
	// Credential names the saved credential the host logs in with, ""
	// for none; the app matches it against the credentials there are.
	// It is a name only: a credential's secret never goes in a list.
	Credential string
	// Su runs the host's terminals as root with su -, waiting for
	// SuPrompt and typing SuPassword.
	Su         bool
	SuPrompt   string
	SuPassword []byte
	// Issues is what the row could not say; a row with any is not saved.
	Issues []Issue
}

// OK reports a row that can be saved.
func (r Row) OK() bool { return len(r.Issues) == 0 }

// Label names the row in the preview.
func (r Row) Label() string {
	if r.Name != "" {
		return r.Name
	}
	if r.Address != "" {
		return r.Address
	}
	return "?"
}

// ReadFile reads the list in the file at path, refusing one larger than a
// list may be before it is read at all.
func ReadFile(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxBytes {
		return nil, ErrTooLarge
	}
	return os.ReadFile(path)
}

// Parse reads a CSV host list and returns its hosts in order. It is a
// table whose first record names the columns, with a host or ip among
// them: anything else is ErrNotCSV. A list with no host in it is
// ErrEmpty; one over the limits, or not UTF-8, fails as such.
func Parse(data []byte) ([]Row, error) {
	if len(data) > maxBytes {
		return nil, ErrTooLarge
	}
	text, ok := decode(data)
	if !ok {
		return nil, ErrEncoding
	}
	records, read := table(text)
	switch {
	case records != nil:
	case !read:
		return nil, ErrEmpty
	default:
		return nil, ErrNotCSV
	}
	rows := rowsOf(records)
	switch {
	case len(rows) == 0:
		return nil, ErrEmpty
	case len(rows) > maxRows:
		return nil, ErrTooLarge
	}
	for i := range rows {
		check(&rows[i])
	}
	return rows, nil
}

// decode is data as text, a UTF-8 byte order mark taken off; ok is false
// for a list that is not UTF-8 (a file from a code page, say).
func decode(data []byte) (string, bool) {
	s := string(data)
	s = strings.TrimPrefix(s, "\ufeff")
	return s, utf8.ValidString(s)
}

// seps are what a table's columns may be split on, in the order they are
// tried.
var seps = []rune{',', ';', '\t'}

// table reads text as the CSV table it is: the records of the first
// separator whose first record names a host column, so that what names
// the columns is what the reader read, blank lines and # comments
// included. records is nil for text no separator reads as such a table;
// read is false for text no separator reads a record from at all, which
// is a list of nothing but blanks and comments.
func table(text string) (records [][]string, read bool) {
	for _, sep := range seps {
		r := csv.NewReader(strings.NewReader(text))
		r.Comma = sep
		r.Comment = '#'
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		recs, err := r.ReadAll()
		if len(recs) == 0 && err == nil {
			continue
		}
		read = true
		if err != nil || !namesHostColumn(recs[0]) {
			continue
		}
		return recs, true
	}
	return nil, read
}

// namesHostColumn reports a first record naming the column a host is read
// from.
func namesHostColumn(header []string) bool {
	for _, cell := range header {
		switch strings.ToLower(strings.TrimSpace(cell)) {
		case "host", "ip":
			return true
		}
	}
	return false
}

// rowsOf is the hosts of a table's records: one host per row, a cell
// under its column name as that column's value, a blank cell as no field.
// Rows without a value are skipped.
func rowsOf(records [][]string) []Row {
	keys := records[0]
	var rows []Row
	for _, rec := range records[1:] {
		var fields []field
		for i, v := range rec[:min(len(rec), len(keys))] {
			key := strings.TrimSpace(keys[i])
			if key == "" {
				continue
			}
			v = strings.TrimSpace(v)
			if v != "" {
				fields = append(fields, field{key, v})
			}
		}
		if len(fields) > 0 {
			rows = append(rows, entry(fields))
		}
	}
	return rows
}

type field struct{ key, value string }

// entry is the host a row's fields describe.
func entry(fields []field) Row {
	var row Row
	for _, f := range fields {
		switch strings.ToLower(f.key) {
		case "host", "ip":
			row.Address = f.value
		case "port":
			n, err := strconv.Atoi(strings.TrimSpace(f.value))
			if err != nil {
				row.Issues = append(row.Issues, Issue{Code: IssuePort})
				continue
			}
			row.Port = n
		case "user", "username":
			row.User = f.value
		case "password":
			row.Password = []byte(f.value)
		case "title", "name", "label":
			row.Name = f.value
		case "group":
			row.Group = f.value
		case "gateway":
			row.Gateway = f.value
		case "credential":
			row.Credential = f.value
		case "su":
			row.Su = truthy(f.value)
		case "suprompt":
			row.SuPrompt = f.value
		case "supassword":
			row.SuPassword = []byte(f.value)
		default:
			row.Issues = append(row.Issues, Issue{Code: IssueField, Field: f.key})
		}
	}
	return row
}

// truthy is whether v means yes: 1, true, yes or on, in any case.
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// check is what a row still cannot say: the things a host needs to be
// saved at all. An address is a host name or an IP: no blank, @, / or =,
// which is also what keeps a key=value field out of a table's host
// column.
func check(r *Row) {
	if r.Address == "" {
		r.Issues = append(r.Issues, Issue{Code: IssueHost})
	} else if strings.ContainsAny(r.Address, " \t/@=") {
		r.Issues = append(r.Issues, Issue{Code: IssueAddress})
	}
	switch {
	case r.Port == 0:
		r.Port = 22
	case r.Port < 1 || r.Port > 65535:
		r.Issues = append(r.Issues, Issue{Code: IssuePort})
	}
	if !r.Su {
		return
	}
	if err := assets.ValidateSuPrompt(strings.TrimSpace(r.SuPrompt)); err != nil {
		r.Issues = append(r.Issues, Issue{Code: IssueSuPrompt})
	}
	if err := assets.ValidateSuPassword(string(r.SuPassword)); err != nil {
		r.Issues = append(r.Issues, Issue{Code: IssueSuPassword})
	}
}
