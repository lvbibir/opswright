package session

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"time"
)

// localRunner runs the scripts in a local shell's Unix environment: an
// executable and the arguments reaching a sh inside it, then the script's
// own. id names the shell the runner belongs to, so that one collector per
// shell is kept (see Collector).
type localRunner struct {
	id     string
	path   string
	prefix []string
}

// localWaitDelay bounds waiting for a local command's output pipes once the
// program it started is gone, so that a process the cancel could not reach
// (a WSL one) cannot hold a collector, or the app, open.
const localWaitDelay = 5 * time.Second

// LocalScript is a Runner running the monitor's, the usage panel's and
// Docker's scripts in a local shell's Unix environment: this computer's own
// sh for a shell that runs on a Unix system, or the WSL distribution of a
// wsl:<distro> shell. ok is false for a shell with no such environment
// (PowerShell, cmd, Git Bash), whose panes say so rather than reading
// nothing.
func LocalScript(sh Shell) (Runner, bool) {
	if !sh.Unix {
		return nil, false
	}
	path, prefix, ok := scriptLauncher(sh)
	if !ok {
		return nil, false
	}
	return &localRunner{id: sh.ID, path: path, prefix: prefix}, true
}

func (r *localRunner) Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
	argv := make([]string, 0, len(r.prefix)+len(args))
	argv = append(append(argv, r.prefix...), args...)
	cmd := exec.CommandContext(ctx, r.path, argv...)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = scriptProcAttr()
	// A cancelled command kills the program it started; a process of that
	// program holding the output pipes must not hold the command, and the
	// app, open.
	cmd.WaitDelay = localWaitDelay
	return cmd.Run()
}

func (r *localRunner) Same(o Runner) bool {
	p, ok := o.(*localRunner)
	return ok && p.id == r.id
}
