package hostlist

import (
	"errors"
	"strings"
	"testing"
)

func TestParseCSV(t *testing.T) {
	for _, tc := range []struct {
		name, data string
	}{
		{name: "commas", data: "host,port,user,password,title,group,su,supassword\n10.0.0.1,22,root,pw,web,prod,true,rootpw\n,,\n"},
		{name: "semicolons", data: "host;port;user;title\n10.0.0.2;2200;admin;db\n"},
		{name: "tabs", data: "host\tport\tuser\n10.0.0.3\t22\tdemo\n"},
		{name: "one column", data: "host\n10.0.0.4\n"},
		{name: "a comment first", data: "# a comment\nhost,port\n10.0.0.5,22\n"},
		{name: "quoted header", data: "\"host\",\"port\"\n\"10.0.0.6\",22\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := Parse([]byte(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 {
				t.Fatalf("rows %d: %+v", len(rows), rows)
			}
			if !rows[0].OK() {
				t.Fatalf("issues %+v", rows[0].Issues)
			}
		})
	}
	rows, err := Parse([]byte("host,port,user,password,credential,title,group,gateway,su,supassword\n10.0.0.1,22,root,pw,prod-key,web,prod,bastion,true,rootpw\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v %v", rows, err)
	}
	r := rows[0]
	if r.Address != "10.0.0.1" || r.Port != 22 || r.User != "root" || string(r.Password) != "pw" ||
		r.Credential != "prod-key" ||
		r.Name != "web" || r.Group != "prod" || r.Gateway != "bastion" || !r.Su || string(r.SuPassword) != "rootpw" {
		t.Fatalf("row %+v", r)
	}
	// The other names of a column are read too, and a quoted cell keeps
	// what it holds.
	rows, err = Parse([]byte("ip,username,label\n10.0.0.5,admin,\"db, 01\"\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v %v", rows, err)
	}
	if r = rows[0]; r.Address != "10.0.0.5" || r.User != "admin" || r.Name != "db, 01" || r.Port != 22 || !r.OK() {
		t.Fatalf("row %+v", r)
	}
}

func TestParseCSVIssues(t *testing.T) {
	rows, err := Parse([]byte("host,port,weird\n" +
		"10.0.0.1,abc,1\n" +
		"10.0.0.2,99999,\n" +
		",22,\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows %d", len(rows))
	}
	if !hasIssue(rows[0], IssuePort) || !hasIssue(rows[0], IssueField) {
		t.Errorf("first %+v", rows[0].Issues)
	}
	if !hasIssue(rows[1], IssuePort) || rows[1].Address != "10.0.0.2" {
		t.Errorf("second %+v", rows[1])
	}
	if !hasIssue(rows[2], IssueHost) || rows[2].OK() {
		t.Errorf("third %+v", rows[2].Issues)
	}
	if rows[0].OK() || rows[1].OK() {
		t.Error("a row with an issue counts as saveable")
	}
}

func TestParseSuIssues(t *testing.T) {
	rows, err := Parse([]byte("host,su,supassword,suprompt\n" +
		"10.0.0.1,1,\"a\x0bb\",\n" +
		"10.0.0.2,1,," + strings.Repeat("p", 65) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !hasIssue(rows[0], IssueSuPassword) {
		t.Errorf("a password with a line break was accepted: %+v", rows[0].Issues)
	}
	if !hasIssue(rows[1], IssueSuPrompt) {
		t.Errorf("a long prompt was accepted: %+v", rows[1].Issues)
	}
}

func TestParseRejects(t *testing.T) {
	if _, err := Parse(nil); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty = %v", err)
	}
	if _, err := Parse([]byte("# only comments\n\n")); !errors.Is(err, ErrEmpty) {
		t.Errorf("comments = %v", err)
	}
	if _, err := Parse([]byte{0xff, 0xfe, 'h', 'o', 's', 't'}); !errors.Is(err, ErrEncoding) {
		t.Errorf("not utf-8 = %v", err)
	}
	// Only a CSV table is read: a line of key=value fields is not one,
	// whatever separates them, and neither is a table without a host.
	for _, text := range []string{
		"host=10.0.0.1 port=22 user=root password=s3cret\n",
		"host=10.0.0.1,port=22\n",
		"port,user\n22,root\n",
		// A comment the reader does not skip, or a line it does not take
		// for blank, is read as the header: it names no column, so the
		// list is refused rather than read from the wrong row.
		" # note\nhost,port\n10.0.0.1,22\n",
		"   \nhost,port\n10.0.0.1,22\n",
	} {
		if _, err := Parse([]byte(text)); !errors.Is(err, ErrNotCSV) {
			t.Errorf("%q = %v", text, err)
		}
	}
	// A key=value field under a host column is not an address either.
	rows, err := Parse([]byte("host\nhost=10.0.0.4\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v %v", rows, err)
	}
	if !hasIssue(rows[0], IssueAddress) || rows[0].OK() {
		t.Errorf("a key=value field was taken for an address: %+v", rows[0])
	}
	if _, err := Parse([]byte("host\n" + strings.Repeat("10.0.0.1\n", maxRows+1))); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too many rows = %v", err)
	}
	if _, err := Parse(make([]byte, maxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too many bytes = %v", err)
	}
}

func TestParseBOMAndCRLF(t *testing.T) {
	// A byte order mark goes, and a carriage return does not end up in a
	// value; one host per line still means one host per line.
	rows, err := Parse([]byte("\ufeffhost,port\r\n10.0.0.1,2200\r\n10.0.0.2\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Address != "10.0.0.1" || rows[0].Port != 2200 || rows[1].Address != "10.0.0.2" {
		t.Fatalf("rows %+v", rows)
	}
}

func hasIssue(r Row, code string) bool {
	for _, i := range r.Issues {
		if i.Code == code {
			return true
		}
	}
	return false
}
