package sftpsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/lvbibir/opswright/internal/session"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// ErrRootPassword: su asked for the root password and none was given, or
// the one given was refused.
var ErrRootPassword = errors.New("sftp: su needs the root password")

// ErrRoot: su could not start the SFTP server; its message follows.
var ErrRoot = errors.New("sftp: su failed")

// ErrRootNoServer: su ran as root, but the server has no sftp-server to
// start.
var ErrRootNoServer = fmt.Errorf("%w: no sftp-server", ErrRoot)

// The marks the root shell writes on its terminal: the SFTP server about
// to start, no SFTP server found, and a shell that is not root's. The
// command typed into the shell holds them in variables and prints them
// bracketed, so that the echo of the command itself is never taken for
// one.
const (
	rootReadyMark    = "opswright-root-ready"
	rootNoServerMark = "opswright-root-no-server"
	rootNotRootMark  = "opswright-root-not-root"
	rootNotRawMark   = "opswright-root-not-raw"
)

// rootTimeout bounds how long su may take to start the server.
var rootTimeout = 30 * time.Second

// A root channel's terminal needs a size; nothing is drawn on it.
const (
	rootCols = 160
	rootRows = 48
)

// rootTail bounds what is kept of the terminal's output to match the
// password prompt in, and to say why su stopped.
const rootTail = 1024

// rootServers are where a server's sftp-server may be; the shell's own
// PATH is asked as well.
var rootServers = []string{
	"/usr/lib/openssh/sftp-server", "/usr/libexec/openssh/sftp-server", "/usr/lib/ssh/sftp-server",
	"/usr/libexec/sftp-server", "/usr/lib/sftp-server", "/usr/libexec/ssh/sftp-server",
	"/usr/lib/misc/sftp-server", "/usr/local/libexec/sftp-server",
}

// rootCommand is what su runs as root: it makes the terminal raw, so that
// it carries the SFTP protocol as it is, says so when that shell is not
// root's, and starts the server's own sftp-server, which takes the
// terminal over.
var rootCommand = `r=` + rootReadyMark + `; n=` + rootNoServerMark + `; x=` + rootNotRootMark + `; t=` + rootNotRawMark +
	`; stty raw -echo 2>/dev/null || { printf '[%s]\n' "$t"; exit 1; }; ` +
	`[ "$(id -u)" = 0 ] || { printf '[%s]\n' "$x"; exit 1; }; for p in ` + strings.Join(rootServers, " ") +
	` "$(command -v sftp-server)"; do if [ -n "$p" ] && [ -x "$p" ]; then printf '[%s]\n' "$r"; exec "$p"; fi; done; ` +
	`printf '[%s]\n' "$n"; exit 127`

// rootLine is the line typed into the shell: su runs rootCommand, quoted
// as one word. Nothing is typed after the password, so that a second
// prompt (a refused password) has nothing to take for one.
var rootLine = "su -c " + session.ShellQuote(rootCommand)

// rootAuth is how a Client opens its channels as root: su is typed into a
// shell of the connection, which types the password when su prints its
// prompt.
type rootAuth struct {
	prompt   string
	password func() []byte
}

// NewRoot is NewContext with the server's own sftp-server run as root:
// every SFTP channel the Client opens goes through su, which types
// password when it prints prompt — the host's own su prompt and password,
// as its terminals are made root with. The password is read as each
// channel opens, so an edit, or an unlock since, takes effect; a nil
// password, or an empty one, types none and fails with ErrRootPassword.
func NewRoot(ctx context.Context, conn *ssh.Client, prompt string, password func() []byte) (*Client, error) {
	c := &Client{conn: conn, operations: operationSlots(conn), root: &rootAuth{prompt: prompt, password: password}}
	sub, err := c.newOperation(ctx)
	if err != nil {
		return nil, err
	}
	return sub, nil
}

// Root reports a client whose SFTP server runs as root.
func (c *Client) Root() bool { return c.root != nil }

// rootOperation is negotiateOperation through su: a shell on a terminal of
// its own, made root, that starts the server's sftp-server on it.
func (c *Client) rootOperation(ctx context.Context) (*Client, error) {
	session, err := c.conn.NewSession()
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { session.Close() })
	defer stop()
	complete := false
	defer func() {
		if !complete {
			session.Close()
		}
	}()
	// su reads its password from the terminal, so the channel needs one.
	// The server then runs on it, made raw by the command that starts it.
	if err := session.RequestPty("xterm", rootRows, rootCols, ssh.TerminalModes{ssh.TTY_OP_ISPEED: 115200, ssh.TTY_OP_OSPEED: 115200}); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRoot, err)
	}
	rd, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	wr, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := session.Shell(); err != nil {
		return nil, err
	}
	// With a terminal, what the shell writes on stderr comes on stdout.
	go io.Copy(io.Discard, stderr)
	t := time.AfterFunc(rootTimeout, func() { session.Close() })
	err = rootHandshake(rd, wr, c.root)
	t.Stop()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	// What the terminal says from now on is not read.
	sc, err := sftp.NewClientPipe(rd, wr)
	if err != nil {
		return nil, err
	}
	complete = true
	return opened(&Client{c: sc, conn: c.conn, operation: session, operations: c.operations, root: c.root}), nil
}

// rootHandshake types the line that makes su start the SFTP server,
// answers the password prompt su prints with the password, and reads what
// the terminal prints until the server is about to start. A prompt that
// comes again is a password refused.
func rootHandshake(out io.Reader, in io.Writer, auth *rootAuth) error {
	// What is typed is not echoed back from the first line on; su's own
	// prompt would silence the terminal while it waits anyway.
	if _, err := io.WriteString(in, "stty -echo 2>/dev/null\n"+rootLine+"\n"); err != nil {
		return err
	}
	pass := []byte(nil)
	if auth.password != nil {
		pass = auth.password()
	}
	defer clear(pass)
	var seen bytes.Buffer
	buf := make([]byte, 512)
	asked := false
	for {
		n, rerr := out.Read(buf)
		seen.Write(buf[:n])
		if seen.Len() > rootTail*2 {
			// Only the tail is of any use: the prompt ends what is
			// printed, and the marks are short.
			b := seen.Bytes()
			seen.Reset()
			seen.Write(b[len(b)-rootTail:])
		}
		text := seen.String()
		switch {
		case !asked && session.SuPromptMatches(text, auth.prompt):
			if len(pass) == 0 {
				return ErrRootPassword
			}
			asked = true
			answer := append(append([]byte(nil), pass...), '\n')
			_, err := in.Write(answer)
			clear(answer)
			if err != nil {
				return err
			}
			// What was printed before the prompt is not kept.
			seen.Reset()
		case asked && session.SuPromptMatches(text, auth.prompt):
			return ErrRootPassword
		case strings.Contains(text, "["+rootReadyMark+"]"):
			return nil
		case strings.Contains(text, "["+rootNoServerMark+"]"):
			return ErrRootNoServer
		case strings.Contains(text, "["+rootNotRootMark+"]"):
			return fmt.Errorf("%w: the shell is not root's", ErrRoot)
		case strings.Contains(text, "["+rootNotRawMark+"]"):
			return fmt.Errorf("%w: the terminal could not be made raw", ErrRoot)
		}
		if rerr != nil {
			// What the terminal printed is not said: the password may be
			// in it, where a terminal still echoes what is typed.
			if errors.Is(rerr, io.EOF) {
				return ErrRoot
			}
			return fmt.Errorf("%w: %w", ErrRoot, rerr)
		}
	}
}
