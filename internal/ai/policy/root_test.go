package policy

import "testing"

// TestRootEngine: a line typed into a terminal switched to root is graded
// as sudo would make it, at least Medium; what is graded higher keeps its
// grade, and other tools and a terminal no longer root are unchanged.
func TestRootEngine(t *testing.T) {
	root := true
	eng := NewRootEngine(func() bool { return root })
	scope := Scope{Home: "/home/ops"}
	send := func(cmd string) Grade {
		return eng.Classify(Action{Where: Remote, Tool: "terminal_send", Command: cmd}, scope)
	}
	if g := send("ls /root"); g.Risk != RiskMedium || g.Category != "permission" || !g.Root {
		t.Fatalf("a read as root: %+v", g)
	}
	// A grade root did not change is still marked as root's.
	if g := send("rm -rf /"); g.Risk != RiskCritical || !g.Root {
		t.Fatalf("a critical line as root: %+v", g)
	}
	if g := eng.Classify(Action{Where: Remote, Tool: "run_command", Command: "ls /root"}, scope); g.Risk != RiskReadOnly || g.Root {
		t.Fatalf("run_command does not run as root: %+v", g)
	}
	if g := eng.Classify(Action{Where: Remote, Tool: "terminal_key", Command: "q"}, scope); g.Risk != RiskReadOnly || g.Root {
		t.Fatalf("a pager key: %+v", g)
	}
	root = false
	if g := send("ls /root"); g.Risk != RiskReadOnly || g.Root {
		t.Fatalf("back to the login user: %+v", g)
	}
}

// TestRunCommandAsRoot: run_command with as_root is graded as sudo would
// make it, never below Medium, like a line typed while root.
func TestRunCommandAsRoot(t *testing.T) {
	eng := NewEngine()
	scope := Scope{Home: "/home/ops"}
	if g := eng.Classify(Action{Where: Remote, Tool: "run_command", Command: "ls /root", Root: true}, scope); g.Risk != RiskMedium || g.Category != "permission" || !g.Root {
		t.Fatalf("an as_root read: %+v", g)
	}
	if g := eng.Classify(Action{Where: Remote, Tool: "run_command", Command: "rm -rf /", Root: true}, scope); g.Risk != RiskCritical || !g.Root {
		t.Fatalf("an as_root delete: %+v", g)
	}
	if g := eng.Classify(Action{Where: Remote, Tool: "run_command", Command: "ls /root"}, scope); g.Risk != RiskReadOnly || g.Root {
		t.Fatalf("a plain read was raised: %+v", g)
	}
}
