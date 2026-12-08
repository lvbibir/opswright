package session

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// A root runner's shell needs a size for its pty; it draws no terminal, so
// any reasonable one does.
const (
	rootCols = 160
	rootRows = 48
)

// RootRunner is a Runner whose scripts run in a shell of its own on an SSH
// connection, made root with su (ShellRunner.Root) the first time it
// runs. A shell's terminal joins stdout and stderr into one stream, and
// echoes what is typed into it, so each script is typed as one command
// and nothing after it: a wrapper of our own runs it, says when it
// starts, keeps its stderr back in a file of its own, and says how it
// ended once everything of it has been printed (ShellRunner.RunFramed).
//
// It runs one command at a time: Run waits for the one before it. A shell
// that su would not make root is not asked again — Failed says why, and a
// caller that may read as the login user instead goes on with the
// connection's own runner. A command that left the shell unusable (the
// connection dropped, or the command was cancelled) closes it, and the
// next one opens another.
type RootRunner struct {
	// client is the connection the shell is opened on; acquire dials one
	// the first time a command runs, for a runner made without it.
	client   *ssh.Client
	acquire  func(context.Context) (*ssh.Client, func(), error)
	release  func()
	cmd      string
	prompt   string
	password func() []byte
	// errFile is where a script's stderr is kept on the server, for the
	// wrapper to print once the script has ended.
	errFile string

	// run serializes the commands. mu guards what is below it and is
	// never held while a command runs, so that Close does not wait for one.
	run    sync.Mutex
	mu     sync.Mutex
	shell  *ShellRunner
	broken error
	closed bool
	// tries counts the elevations that failed in a row without su
	// refusing the password: a shell that never answers once the
	// password is typed would otherwise be asked again, with the
	// password, at every read.
	tries int
}

// rootTries is how many elevations in a row may fail for a reason su
// itself did not give before nothing is typed again.
const rootTries = 3

// NewRootRunner returns a runner that makes a shell of its own on client
// root with cmd (e.g. "su -"), typing password when the shell prints
// prompt. The caller owns client: closing the runner closes only its
// shell. Nothing is dialed or typed until the first Run.
func NewRootRunner(client *ssh.Client, cmd, prompt string, password func() []byte) *RootRunner {
	return &RootRunner{client: client, cmd: cmd, prompt: prompt, password: password,
		errFile: "/tmp/.opswright-" + newTag() + ".err"}
}

// NewRootRunnerOn is NewRootRunner for a connection that is not there yet:
// acquire dials it the first time a command runs, and the func it returns
// lets it go when the runner closes. A caller that reads a server through
// the connection of a terminal of its own wants this: the terminal's
// connection is left as it was, with the one terminal session the server
// may look for.
func NewRootRunnerOn(acquire func(context.Context) (*ssh.Client, func(), error), cmd, prompt string, password func() []byte) *RootRunner {
	r := NewRootRunner(nil, cmd, prompt, password)
	r.acquire = acquire
	return r
}

// Failed reports why the shell was not made root, nil while it is root or
// has not been asked yet.
func (r *RootRunner) Failed() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.broken
}

// Same reports whether o is this runner: the same shell, and so the same
// readings.
func (r *RootRunner) Same(o Runner) bool {
	p, ok := o.(*RootRunner)
	return ok && p == r
}

// Close ends the runner's shell, and lets its connection go when it
// dialed it. A command still running on the shell fails.
func (r *RootRunner) Close() error {
	r.mu.Lock()
	r.closed = true
	sh, release := r.shell, r.release
	r.shell, r.release = nil, nil
	r.mu.Unlock()
	var err error
	if sh != nil {
		err = sh.Close()
	}
	if release != nil {
		release()
	}
	return err
}

// Run runs script as root with args as its $1, $2 …, the script's stdout
// going to stdout as it prints and its stderr to stderr. It returns nil
// when the script left with status 0, a *StatusError when it left with
// another status, and the reason why nothing ran otherwise.
func (r *RootRunner) Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
	r.run.Lock()
	defer r.run.Unlock()
	sh, err := r.open(ctx)
	if err != nil {
		return err
	}
	tag := newTag()
	start, end, done := rootStartMark(tag), rootEndMark(tag), rootDoneMark(tag)
	line, err := sh.RunFramed(ctx, rootScript(script, args, start, end, done, r.errFile), [3][]byte{
		[]byte("[" + start + "]"),
		[]byte("[" + end + "] "),
		[]byte("[" + done + "]"),
	}, stdout, stderr)
	r.finish(sh, err == nil)
	if err != nil {
		return err
	}
	code, aerr := strconv.Atoi(strings.TrimSpace(string(line)))
	if aerr != nil {
		return errors.New("session: the root shell's status was unreadable")
	}
	if code == 0 {
		return nil
	}
	return &StatusError{Code: code}
}

// open is the shell the next command runs in: the one left by the command
// before it, or a new one made root. A shell that su would not make root
// is remembered as broken, and nothing is typed again.
func (r *RootRunner) open(ctx context.Context) (*ShellRunner, error) {
	r.mu.Lock()
	switch {
	case r.closed:
		r.mu.Unlock()
		return nil, errors.New("session: the root shell is closed")
	case r.broken != nil:
		err := r.broken
		r.mu.Unlock()
		return nil, err
	case r.shell != nil:
		sh := r.shell
		r.mu.Unlock()
		return sh, nil
	}
	r.mu.Unlock()
	if r.client == nil {
		if r.acquire == nil {
			return nil, errors.New("session: no connection for the root shell")
		}
		client, release, err := r.acquire(ctx)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			release()
			return nil, errors.New("session: the root shell is closed")
		}
		r.client, r.release = client, release
		r.mu.Unlock()
	}
	// Close may have let the connection go since it was read: what is
	// typed into it from here on is checked again when the shell is kept.
	r.mu.Lock()
	client, closed := r.client, r.closed
	r.mu.Unlock()
	if closed {
		return nil, errors.New("session: the root shell is closed")
	}
	sh, err := NewShellRunner(client, rootCols, rootRows)
	if err != nil {
		return nil, err
	}
	// su's own refusals are final: nothing is typed again. Any other
	// failure is tried again, until rootTries of them in a row say the
	// server never makes a shell root; a command that was cancelled, or
	// a channel that dropped, is one of those.
	fail := func(err error) error {
		sh.Close()
		r.mu.Lock()
		r.tries++
		final := errors.Is(err, ErrElevateNoPassword) || errors.Is(err, ErrElevateNoPrompt) ||
			errors.Is(err, ErrElevateRefused) || r.tries >= rootTries
		if final {
			r.broken = err
		}
		r.mu.Unlock()
		return err
	}
	if err := sh.Root(ctx, r.cmd, r.prompt, r.password); err != nil {
		return nil, fail(err)
	}
	if _, err := sh.Run(ctx, rootQuiet, nil); err != nil {
		return nil, fail(err)
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		sh.Close()
		return nil, errors.New("session: the root shell is closed")
	}
	r.shell, r.tries = sh, 0
	r.mu.Unlock()
	return sh, nil
}

// finish ends a command on sh: the shell stays for the next one while it
// is sound, and is closed and forgotten otherwise.
func (r *RootRunner) finish(sh *ShellRunner, sound bool) {
	r.mu.Lock()
	if !sound && r.shell == sh {
		r.shell = nil
	}
	r.mu.Unlock()
	if !sound {
		sh.Close()
	}
}

// rootQuiet is typed into the root shell before any script is: a script
// is typed into that shell line by line, and a shell that expands history
// would expand the "!" of a case pattern (""|*[!0-9]*)) as it reads a
// line, and refuse it. bind says whether the shell is bash, the only one
// where set +H is safe: in dash it ends the shell. zsh has its own
// switch, and neither is found in a shell that needs neither.
const rootQuiet = `command -v bind >/dev/null 2>&1 && set +H 2>/dev/null; setopt nobanghist 2>/dev/null; :`

// rootStartMark is what the wrapper prints before the script's first
// byte, rootEndMark what it prints before the status the script left,
// with the stderr it kept back after it, and rootDoneMark that all of it
// has been printed. None of them starts a line: a mark that began with a
// newline would hold back the newline every line of output ends with,
// until the next one came. The wrapper holds them in variables and prints them
// bracketed, so that the text typed into the shell never holds one and a
// terminal echoing it is never taken to have printed one.
func rootStartMark(tag string) string { return "opswright_start_" + tag }
func rootEndMark(tag string) string   { return "opswright_end_" + tag }
func rootDoneMark(tag string) string  { return "opswright_done_" + tag }

// rootScript is what is typed into the root shell to run script with args
// as its $1, $2 …: one command, and nothing typed after it, so that a
// terminal echoing what is typed cannot put an end to it. It runs a
// wrapper of our own around script, which says when it starts, keeps the
// script's stderr back in errFile so that the two streams stay apart
// though the shell's terminal joins them, and says how the script ended
// and when everything of it has been printed. The script's own stdout
// goes straight to the terminal, so a command that prints as it goes is
// read as it goes.
func rootScript(script string, args []string, start, end, done, errFile string) string {
	delim := "__opswright_script_" + newTag() + "__"
	var b strings.Builder
	b.WriteString("sh -s --")
	for _, a := range args {
		b.WriteString(" " + ShellQuote(a))
	}
	b.WriteString(" <<'" + delim + "'\n")
	b.WriteString("s=" + start + "; x=" + end + "; y=" + done + "; e=" + errFile + "\n")
	b.WriteString(`printf '[%s]' "$s"` + "\n")
	b.WriteString(`trap 'rc=$?; printf "[%s] %s\n" "$x" "$rc"; [ -n "$e" ] && { cat "$e" 2>/dev/null; rm -f "$e"; }; printf "[%s]" "$y"' EXIT` + "\n")
	b.WriteString(`trap 'exit 130' INT` + "\n")
	b.WriteString(`: >"$e" 2>/dev/null || e=` + "\n")
	b.WriteString(`[ -n "$e" ] && { chmod 600 "$e" 2>/dev/null; exec 2>"$e"; }` + "\n")
	b.WriteString(strings.TrimSuffix(script, "\n"))
	b.WriteString("\n" + delim)
	return b.String()
}
