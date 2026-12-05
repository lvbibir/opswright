package policy

import (
	"strings"
	"testing"
	"time"
)

// TestVerdictOf covers the vocabulary one audit record carries: every
// decider maps to its verdict, including one that never asked.
func TestVerdictOf(t *testing.T) {
	for _, tc := range []struct {
		v           Verdict
		wantVerdict string
		wantDecider string
	}{
		{Verdict{Decision: Decision{By: ByRule}, Run: true}, "auto", "rule"},
		{Verdict{Decision: Decision{By: ByReviewer}, Run: true}, "reviewer-allow", "reviewer"},
		{Verdict{Decision: Decision{By: ByUser}, Run: true}, "user-allow", "user"},
		{Verdict{Decision: Decision{By: ByFull}, Run: true}, "full", "full"},
		{Verdict{Decision: Decision{By: ByNoAsk}, Run: true}, "no-ask", "no-ask"},
		{Verdict{Answer: TimedOut}, "timeout", "user"},
		{Verdict{Answer: Cancelled}, "cancelled", "user"},
		{Verdict{Answer: Reject}, "reject", "user"},
	} {
		verdict, decider := verdictOf(tc.v)
		if verdict != tc.wantVerdict || decider != tc.wantDecider {
			t.Errorf("verdictOf(%+v) = %q, %q", tc.v, verdict, decider)
		}
	}
}

// TestRecordOfMapsTheAction: the one place an audit record is built maps
// the action, the grade and the session's identity.
func TestRecordOfMapsTheAction(t *testing.T) {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	meta := Meta{SessionID: "s-1", PaneID: "p-1", Agent: "mcp", Host: "h-1", Now: func() time.Time { return at }}
	diff := "--- a\n+++ b\n-old\n+new\n+more\n"
	rec := RecordOf(meta, Action{Where: Remote, Tool: "run_command", Command: "cat $HOME/.netrc", Dir: "/srv", Root: true},
		Verdict{Decision: Decision{Grade: Grade{Category: "sensitive-read", Risk: RiskMedium, Root: true}, By: ByNoAsk}, Run: true}, diff)

	if rec.Time != at || rec.SessionID != "s-1" || rec.PaneID != "p-1" || rec.Agent != "mcp" || rec.Host != "h-1" {
		t.Fatalf("identity: %+v", rec)
	}
	if rec.Where != "remote" || rec.Category != "sensitive-read" || rec.Risk != "medium" {
		t.Fatalf("grade: %+v", rec)
	}
	if rec.Command != "cat $HOME/.netrc" || !rec.AsRoot {
		t.Fatalf("action: %+v", rec)
	}
	if rec.Verdict != "no-ask" || rec.Decider != "no-ask" {
		t.Fatalf("verdict: %+v", rec)
	}
	if rec.DiffHash == "" || rec.DiffLines.Added != 2 || rec.DiffLines.Removed != 1 {
		t.Fatalf("diff: %+v", rec)
	}
}

// TestRecordOfFallsBackToThePath: a file tool carries no command, so the
// record shows the redacted path instead.
func TestRecordOfFallsBackToThePath(t *testing.T) {
	rec := RecordOf(Meta{}, Action{Where: Remote, Tool: "read_file", Path: "/etc/passwd"},
		Verdict{Decision: Decision{By: ByRule}, Run: true}, "")
	if !strings.Contains(rec.Command, "/etc/passwd") {
		t.Fatalf("command %q", rec.Command)
	}
	if rec.ExitCode != nil {
		t.Fatalf("a refused record has an exit code: %+v", rec)
	}
}
