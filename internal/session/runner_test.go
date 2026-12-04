package session

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

// localFake is a Runner standing for a target that is not an SSH
// connection: it writes the frames it was given and stays up until it is
// cancelled, as a metrics command does.
type localFake struct {
	id     string
	frames string
	starts atomic.Int32
}

func (f *localFake) Run(ctx context.Context, _ string, _ []string, stdout, _ io.Writer) error {
	f.starts.Add(1)
	io.WriteString(stdout, f.frames)
	<-ctx.Done()
	return ctx.Err()
}

func (f *localFake) Same(o Runner) bool {
	p, ok := o.(*localFake)
	return ok && p.id == f.id
}

// TestScriptCommandQuotesArgs: the script travels on stdin, its checked
// arguments are single words of the command line, after sh -s --.
func TestScriptCommandQuotesArgs(t *testing.T) {
	if got := scriptCommand([]string{"/mnt/my disk", "a'b"}); got != "sh -s -- '/mnt/my disk' 'a'\\''b'" {
		t.Fatalf("command %q", got)
	}
	if got := scriptCommand(nil); got != "sh -s --" {
		t.Fatalf("no arguments: %q", got)
	}
}

// TestExitStatus: a failed command's status is its own, whether it is an
// SSH channel's or a local process's, and -1 when it has none.
func TestExitStatus(t *testing.T) {
	sh := skipNoSh(t)
	if got := ExitStatus(exec.Command(sh, "-c", "exit 7").Run()); got != 7 {
		t.Errorf("exit status %d, want 7", got)
	}
	if got := ExitStatus(errors.New("broken pipe")); got != -1 {
		t.Errorf("status of a broken pipe %d, want -1", got)
	}
	if got := ExitStatus(nil); got != -1 {
		t.Errorf("status of no failure %d, want -1", got)
	}
}

// TestCollectorKeepsOneTargetPerShell: a local target is the shell it
// names, not the value that names it: the same shell keeps one run, and
// another shell starts the command again.
func TestCollectorKeepsOneTargetPerShell(t *testing.T) {
	c := NewCollector()
	defer c.Stop()
	first := &localFake{id: "wsl:Ubuntu", frames: twoFrames()}
	c.Start(first, 2, "")
	waitFor(t, "cpu", func() bool {
		r, reason := c.View()
		return reason == "" && r.CPUOK && r.CPU == 50
	})
	c.Start(first, 2, "")
	// Another value naming the same shell is the same target: nothing
	// starts over.
	c.Start(&localFake{id: "wsl:Ubuntu", frames: twoFrames()}, 2, "")
	time.Sleep(100 * time.Millisecond)
	if n := first.starts.Load(); n != 1 {
		t.Fatalf("the same shell started %d commands", n)
	}

	other := &localFake{id: "wsl:Debian", frames: twoFrames()}
	c.Start(other, 2, "")
	waitFor(t, "the other shell", func() bool { return other.starts.Load() == 1 })
	waitFor(t, "its reading", func() bool {
		r, reason := c.View()
		return reason == "" && r.OS == "linux"
	})
}

// TestCollectorLocalFailureDoesNotRetry: a local target that failed is not
// asked again, as an SSH connection that failed is not.
func TestCollectorLocalFailureDoesNotRetry(t *testing.T) {
	c := NewCollector()
	defer c.Stop()
	f := &localFake{id: "wsl:Ubuntu", frames: "bogus\n"}
	c.Start(f, 1, "")
	waitFor(t, "parse failure", func() bool {
		_, reason := c.View()
		return reason == ReasonParse
	})
	c.Start(f, 2, "")
	time.Sleep(150 * time.Millisecond)
	if n := f.starts.Load(); n != 1 {
		t.Fatalf("retried a failed target: %d", n)
	}
}
