package session

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Runner runs one POSIX shell script on a target: an SSH connection's exec
// channel, or a shell on this computer. The script goes to sh's standard
// input (sh -s) and args become its $1, $2 …, so a caller passes only
// tokens it has checked: nothing of a script reaches a command line, which
// Dropbear limits and a Windows command line quotes again.
type Runner interface {
	Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error
	// Same reports whether o is the same target as this runner: the same
	// SSH connection (a reconnect is another one), or the same local shell,
	// which lasts a run. A collector keeps its reading while the target is
	// the same and starts over with another.
	Same(o Runner) bool
}

// SSH is the Runner of an SSH connection's exec channel. The client is the
// caller's: a runner never dials one and never closes it.
type SSH struct{ Client *ssh.Client }

func (s SSH) Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
	return execStarted(ctx, s.Client, scriptCommand(args), execStreams{
		stdin: strings.NewReader(script), stdout: stdout, stderr: stderr,
	}, nil)
}

func (s SSH) Same(o Runner) bool {
	p, ok := o.(SSH)
	return ok && p.Client == s.Client
}

// scriptCommand is the command line running a script read from stdin, its
// args the script's $1, $2 …: no script text is in it.
func scriptCommand(args []string) string {
	cmd := "sh -s --"
	for _, a := range args {
		cmd += " " + ShellQuote(a)
	}
	return cmd
}

// StatusError is a command that ran and left with a status of its own,
// as a Runner reading a shell's status reports it (RootRunner).
type StatusError struct{ Code int }

func (e *StatusError) Error() string {
	return "session: the command exited with status " + strconv.Itoa(e.Code)
}

// ExitStatus is the exit status of a command that failed, -1 when it has
// none: an SSH channel's status, a local process's, or a shell runner's.
func ExitStatus(err error) int {
	var status *StatusError
	if errors.As(err, &status) {
		return status.Code
	}
	var sshExit *ssh.ExitError
	if errors.As(err, &sshExit) {
		return sshExit.ExitStatus()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}
