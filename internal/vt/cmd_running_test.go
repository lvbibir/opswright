package vt

import "testing"

// TestCmdRunning: a command runs from its C mark until a D, A or B
// mark follows, whatever the counts.
func TestCmdRunning(t *testing.T) {
	term := New(40, 4)
	for _, step := range []struct {
		seq  string
		want bool
	}{
		{"\x1b]133;A\x07$ \x1b]133;B\x07", false},
		{"\x1b]133;D\x07", false},
		{"\x1b]133;C\x07", true},
		{"output\r\n", true},
		{"\x1b]133;D;0\x07", false},
		{"\x1b]133;C\x07", true},
		{"\x1b]133;A\x07", false},
		{"\x1b]133;C\x07", true},
		{"\x1b]133;B\x07", false},
	} {
		term.WriteString(step.seq)
		if got := term.CmdRunning(); got != step.want {
			t.Fatalf("after %q: running %v, want %v", step.seq, got, step.want)
		}
	}
	term.ResetOutputStream()
	if term.CmdRunning() {
		t.Fatal("command state survived a new output stream")
	}
}
