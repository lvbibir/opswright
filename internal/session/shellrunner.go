package session

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// ShellRunner runs commands over a shell channel of a connection whose
// server allows no exec channel: a jump server that only routes to a
// host, where the terminal and nothing else is served. It types each
// command into the shell and reads its output back between a random mark,
// as cwdShell reads a directory, but on a shell of its own that stays
// open between commands. A caller gives a runner a connection of its own,
// so nothing it types reaches a user's terminal; a pty, if there is one,
// merges stdout and stderr into the one stream it reads.
type ShellRunner struct {
	sess *ssh.Session
	in   io.WriteCloser

	mu      sync.Mutex
	pending []byte // output read past the last answer
	chunks  chan []byte
	done    chan struct{}
	err     error
	once    sync.Once
}

// shellReadyTryWait and shellReadyTries bound a new shell's handshake: the
// preamble is sent again, after this long each time, until the shell
// answers, because a bastion that routes a connection may discard what is
// typed before its shell takes over. A shell that never answers (no shell,
// a login that hangs) leaves NewShellRunner an error with what it said.
const (
	shellReadyTries   = 4
	shellReadyTryWait = 4 * time.Second
)

// shellKillWait bounds waiting for the mark after interrupting a command,
// so that the shell is left clean for the next one.
const shellKillWait = 3 * time.Second

// shellPreamble quiets a shell the runner types into before it sends
// anything: errexit off, so one failing command does not end the shell
// before the mark, bracketed paste off, so readline (bash's line editor)
// writes no \x1b[?2004h/l and no carriage returns around a line, no echo,
// so what is typed is not read back, no onlcr, so a newline is one byte,
// noflsh, so the mark typed behind a command survives a Ctrl-C, no prompt
// and nothing printed before a command, so nothing between answers is the
// shell's own, and no history, so what the runner types (a monitor's
// script among it) stays out of the account's history file. unset
// HISTFILE is on a line of its own: a zsh with INC_APPEND_HISTORY adds a
// line to its file when the line is entered, before anything on it runs,
// so only this short first line can be kept; nothing after it is. set +o
// history is bash's, guarded by BASH_VERSION (defaulted, so a shell with
// nounset still expands it) because zsh aborts the whole line on an
// unknown option; the ready mark is printed only once HISTFILE is unset,
// so a dropped first line gets the preamble sent again. bind and PS0 are
// bash's; a shell without them has neither to quiet.
const shellPreamble = `unset HISTFILE 2>/dev/null
set +e 2>/dev/null; [ -n "${BASH_VERSION:-}" ] && set +o history 2>/dev/null; bind 'set enable-bracketed-paste off' 2>/dev/null; stty -echo -onlcr noflsh 2>/dev/null; PS0=; PS1=; PS2=; PROMPT_COMMAND=; unset PROMPT_COMMAND 2>/dev/null`

// NewShellRunner opens a shell on client, quiets it, and returns a runner
// that types commands into it. The caller owns client: closing the runner
// closes only its channel.
func NewShellRunner(client *ssh.Client, cols, rows int) (*ShellRunner, error) {
	if client == nil {
		return nil, errors.New("session: no client")
	}
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	// A pty makes stty() work and is what a bastion's shell assumes;
	// whether the server gives one or not, the mark framing is the same.
	_ = sess.RequestPty("xterm", rows, cols, ssh.TerminalModes{ssh.TTY_OP_ISPEED: 115200, ssh.TTY_OP_OSPEED: 115200})
	in, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}
	r := &ShellRunner{sess: sess, in: in, chunks: make(chan []byte, 32), done: make(chan struct{})}
	go r.read(out)
	if err := r.ready(); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// read passes the shell's output to chunks, until it ends.
func (r *ShellRunner) read(out io.Reader) {
	defer close(r.chunks)
	buf := make([]byte, 8192)
	for {
		n, err := out.Read(buf)
		if n > 0 {
			p := append([]byte(nil), buf[:n]...)
			select {
			case r.chunks <- p:
			case <-r.done:
				return
			}
		}
		if err != nil {
			r.mu.Lock()
			r.err = err
			r.mu.Unlock()
			return
		}
	}
}

// ready quiets the shell and waits for it to answer a mark, so that a
// login banner, a prompt and any echo are behind us before the first
// command. The preamble is sent again until the shell answers, so that a
// bastion discarding what is typed before its shell takes over does not
// lose it.
func (r *ShellRunner) ready() error {
	tag := newTag()
	// The mark is written from a variable and bracketed, so that a shell
	// echoing what is typed is never taken to have printed it. It is
	// printed only once HISTFILE is unset: a bastion that drops the first
	// line of the preamble must not get an answer from the second.
	line := shellPreamble + `; [ -z "${HISTFILE+x}" ] && { m=__` + tag + `__; printf '\n[%s]\n' "$m"; }`
	for i := 0; i < shellReadyTries; i++ {
		if _, err := io.WriteString(r.in, line+"\n"); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), shellReadyTryWait)
		_, err := r.readUntil(ctx, []byte("\n[__"+tag+"__]"))
		cancel()
		if err == nil {
			// What the shell printed while getting ready is not the first
			// command's.
			r.clear()
			return nil
		}
		r.mu.Lock()
		dead := r.err != nil
		r.mu.Unlock()
		if dead {
			return err
		}
	}
	// What the shell printed is not said: the password may be in it,
	// where a terminal still echoes what is typed.
	return errors.New("session: the shell answered nothing")
}

// Run types body into the shell and returns its exit status, streaming
// what it prints to out. A cancelled ctx interrupts the command (Ctrl-C)
// and returns ctx.Err() once the shell is clean again.
func (r *ShellRunner) Run(ctx context.Context, body string, out io.Writer) (int, error) {
	tag := newTag()
	if _, err := io.WriteString(r.in, body+"\n"); err != nil {
		return -1, err
	}
	// The mark is a separate, later line so that a Ctrl-C, which abandons
	// the rest of the line it interrupts, cannot take it with it. It is
	// written from a variable and bracketed, so that a shell echoing what
	// is typed is never taken to have printed it; the status is kept
	// before the assignment, which would make it 0.
	if _, err := io.WriteString(r.in, `n=$?; m=__`+tag+`__; printf '\n[%s] %s\n' "$m" "$n"`+"\n"); err != nil {
		return -1, err
	}
	mark := []byte("\n[__" + tag + "__] ")
	before, err := r.readUntil(ctx, mark)
	if err != nil {
		r.interrupt(mark, out)
		return -1, err
	}
	if out != nil {
		out.Write(before)
	}
	line, err := r.readLine(ctx)
	if err != nil {
		return -1, err
	}
	code, aerr := strconv.Atoi(strings.TrimSpace(string(line)))
	if aerr != nil {
		return -1, errors.New("session: the shell's status was unreadable")
	}
	return code, nil
}

// stream hands what the shell prints to out as it comes, up to mark, which
// is left in pending with what follows it. The bytes at the end that may
// still turn out to be the start of the mark are held back until the
// output after them arrives, so that a mark split across reads is still
// found; nothing else waits.
func (r *ShellRunner) stream(ctx context.Context, mark []byte, out io.Writer) error {
	// flush takes what pending holds: everything before the mark when it
	// is there, else all but the bytes that may begin it. It reports
	// whether the mark was found.
	flush := func() bool {
		r.mu.Lock()
		p := r.pending
		found := false
		if i := bytes.Index(p, mark); i >= 0 {
			r.pending = append([]byte(nil), p[i+len(mark):]...)
			p, found = p[:i], true
		} else {
			n := partialTail(p, mark)
			r.pending = append([]byte(nil), p[len(p)-n:]...)
			p = p[:len(p)-n]
		}
		r.mu.Unlock()
		if out != nil && len(p) > 0 {
			out.Write(p)
		}
		return found
	}
	for {
		if flush() {
			return nil
		}
		select {
		case <-ctx.Done():
			if flush() {
				return nil // it ended just as the context did
			}
			return ctx.Err()
		case chunk, ok := <-r.chunks:
			if !ok {
				if flush() {
					return nil
				}
				return r.ended()
			}
			r.mu.Lock()
			r.pending = append(r.pending, chunk...)
			r.mu.Unlock()
		}
	}
}

// partialTail is how many bytes at the end of p may still turn out to be
// the start of mark: the longest prefix of mark that p ends with.
func partialTail(p, mark []byte) int {
	for n := min(len(mark)-1, len(p)); n > 0; n-- {
		if bytes.HasSuffix(p, mark[:n]) {
			return n
		}
	}
	return 0
}

// RunFramed types body into the shell and reads what it prints as it
// comes, split at the three marks body prints itself: what comes before
// the first is dropped (what the shell printed while it read what was
// typed, and its echo), what comes between the first and the second goes
// to out, the line after the second is returned, and what comes between
// the second and the third goes to tail. Nothing is typed after body, so
// that a terminal echoing what is typed cannot put an end to the command
// before it is over; what the shell prints after the third mark is left
// behind, and dropped by the next command. A cancelled ctx interrupts the
// command and drops what it printed: the caller closes the shell.
func (r *ShellRunner) RunFramed(ctx context.Context, body string, marks [3][]byte, out, tail io.Writer) ([]byte, error) {
	r.clear()
	if _, err := io.WriteString(r.in, body+"\n"); err != nil {
		return nil, err
	}
	if err := r.stream(ctx, marks[0], nil); err != nil {
		return nil, r.stop(err)
	}
	if err := r.stream(ctx, marks[1], out); err != nil {
		return nil, r.stop(err)
	}
	line, err := r.readLine(ctx)
	if err != nil {
		return nil, r.stop(err)
	}
	if err := r.stream(ctx, marks[2], tail); err != nil {
		return nil, r.stop(err)
	}
	return line, nil
}

// stop ends a command a cancelled RunFramed left running: the shell is
// interrupted, and what it printed is dropped.
func (r *ShellRunner) stop(err error) error {
	io.WriteString(r.in, "\x03")
	r.clear()
	return err
}

// interrupt stops the command a cancelled Run left running, then reads to
// its mark so the shell is at a clean prompt for the next command.
func (r *ShellRunner) interrupt(mark []byte, out io.Writer) {
	io.WriteString(r.in, "\x03")
	ctx, cancel := context.WithTimeout(context.Background(), shellKillWait)
	defer cancel()
	if before, err := r.readUntil(ctx, mark); err == nil {
		if out != nil {
			out.Write(before)
		}
		r.readLine(ctx)
	}
	r.clear()
}

func (r *ShellRunner) clear() {
	r.mu.Lock()
	r.pending = nil
	r.mu.Unlock()
}

// readUntil returns the bytes before mark and leaves what follows in
// pending, waiting for output as it comes. On ctx.Done or the shell
// ending it returns an error, the mark if it had arrived after all.
func (r *ShellRunner) readUntil(ctx context.Context, mark []byte) ([]byte, error) {
	cut := func(p []byte) ([]byte, []byte, bool) {
		i := bytes.Index(p, mark)
		if i < 0 {
			return nil, nil, false
		}
		return append([]byte(nil), p[:i]...), p[i+len(mark):], true
	}
	return r.wait(ctx, cut)
}

// readLine returns the buffered line before the next newline.
func (r *ShellRunner) readLine(ctx context.Context) ([]byte, error) {
	cut := func(p []byte) ([]byte, []byte, bool) {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			return nil, nil, false
		}
		return append([]byte(nil), p[:i]...), p[i+1:], true
	}
	return r.wait(ctx, cut)
}

// wait buffers output until cut finds what it wants, and returns the part
// before it, keeping the rest.
func (r *ShellRunner) wait(ctx context.Context, cut func([]byte) ([]byte, []byte, bool)) ([]byte, error) {
	for {
		r.mu.Lock()
		before, rest, ok := cut(r.pending)
		if ok {
			r.pending = rest
		}
		r.mu.Unlock()
		if ok {
			return before, nil
		}
		select {
		case <-ctx.Done():
			return r.cutOr(ctx.Err(), cut)
		case chunk, ok := <-r.chunks:
			if !ok {
				return r.cutOr(r.ended(), cut)
			}
			r.mu.Lock()
			r.pending = append(r.pending, chunk...)
			r.mu.Unlock()
		}
	}
}

// cutOr is wait's last look after ctx ended or the shell did: output that
// arrived just then still counts.
func (r *ShellRunner) cutOr(err error, cut func([]byte) ([]byte, []byte, bool)) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if before, rest, ok := cut(r.pending); ok {
		r.pending = rest
		return before, nil
	}
	return nil, err
}

func (r *ShellRunner) ended() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	return io.EOF
}

// Close ends the runner's shell.
func (r *ShellRunner) Close() error {
	r.once.Do(func() {
		close(r.done)
		r.sess.Close()
	})
	return nil
}
