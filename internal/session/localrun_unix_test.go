//go:build !windows

package session

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLocalScriptRunsScript: a shell of a Unix environment runs the
// panels' scripts on this computer: the script on stdin, its arguments as
// $1 …, and the exit status its own. A shell with no such environment runs
// none.
func TestLocalScriptRunsScript(t *testing.T) {
	if _, ok := LocalScript(Shell{ID: "pwsh", Path: "/bin/sh", Unix: false}); ok {
		t.Fatal("a shell with no Unix environment runs scripts")
	}
	r, ok := LocalScript(Shell{ID: "/bin/sh", Path: "/bin/sh", Unix: true})
	if !ok {
		t.Fatal("this computer's shell runs no scripts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errb strings.Builder
	if err := r.Run(ctx, `printf '%s\n' "$1" "$2"`, []string{"hello", "a b"}, &out, &errb); err != nil {
		t.Fatalf("run: %v %s", err, errb.String())
	}
	if out.String() != "hello\na b\n" {
		t.Fatalf("output %q", out.String())
	}
	out.Reset()
	err := r.Run(ctx, "exit 7", nil, &out, &errb)
	if got := ExitStatus(err); got != 7 {
		t.Fatalf("exit status %d (%v), want 7", got, err)
	}
}

// TestLocalScriptReadsProcs: the usage panel's script reads this computer's
// own processes through the local runner.
func TestLocalScriptReadsProcs(t *testing.T) {
	r, ok := LocalScript(Shells()[0])
	if !ok {
		t.Fatal("this computer's shell runs no scripts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := ReadProcs(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUTotal == 0 || s.CPUs < 1 {
		t.Fatalf("sample %+v", s)
	}
	if _, ok := s.Procs[os.Getpid()]; !ok {
		t.Fatal("this process is not among the sample's")
	}
}

// TestLocalScriptSame: two runners of the same shell are the same target;
// another shell's is another.
func TestLocalScriptSame(t *testing.T) {
	a, ok := LocalScript(Shell{ID: "/bin/sh", Path: "/bin/sh", Unix: true})
	if !ok {
		t.Fatal("this computer's shell runs no scripts")
	}
	b, _ := LocalScript(Shell{ID: "/bin/sh", Path: "/bin/dash", Unix: true})
	c, _ := LocalScript(Shell{ID: "/bin/zsh", Path: "/bin/zsh", Unix: true})
	if !a.Same(b) {
		t.Error("the same shell twice is not the same target")
	}
	if a.Same(c) {
		t.Error("another shell is the same target")
	}
	if a.Same(SSH{}) {
		t.Error("an SSH connection is a local shell")
	}
}
