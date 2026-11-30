//go:build !windows

package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/lvbibir/opswright/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// fakeSu writes a su and an id into a temp folder: su asks for pw and,
// when it is given, starts a shell that the pair mark as root's, so Root's
// own id check sees uid 0. id prints 0 only in that shell, so a refused
// password leaves the login user's id in place.
func fakeSu(t *testing.T, pw string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("su", fmt.Sprintf("#!/bin/sh\nprintf 'Password: '\nread -r p\n"+
		"[ \"$p\" = '%s' ] || { printf 'su: Authentication failure\\n' >&2; exit 1; }\n"+
		"FAKE_ROOT=1; export FAKE_ROOT\nexec /bin/sh\n", pw))
	// 1000 is the login user, 0 only the shell su started: this test may
	// itself run as root, so the real id cannot be trusted for that.
	write("id", "#!/bin/sh\n[ -n \"$FAKE_ROOT\" ] && echo 0 || echo 1000\n")
	return dir
}

// ptyShellOnPath is the shell hook of the other shell runner tests, with
// dir first on the shell's PATH, so the shell finds the fake su and id.
// The shell is started without rc files, which would otherwise reset PATH.
func ptyShellOnPath(dir string) sshtest.Shell {
	return func(ch ssh.Channel, _ sshtest.PTY, resize <-chan sshtest.PTY) int {
		cmd := exec.Command("/bin/bash", "--noprofile", "--norc")
		env := make([]string, 0, len(os.Environ())+1)
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "PATH=") {
				env = append(env, e)
			}
		}
		cmd.Env = append(env, "PATH="+dir+":"+os.Getenv("PATH"))
		ptmx, err := pty.Start(cmd)
		if err != nil {
			return 127
		}
		defer ptmx.Close()
		go func() {
			for p := range resize {
				pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)})
			}
		}()
		go io.Copy(ptmx, ch)
		io.Copy(ch, ptmx)
		return 0
	}
}

func rootedRunner(t *testing.T, pw string) *ShellRunner {
	t.Helper()
	srv := server(t)
	srv.Shell = ptyShellOnPath(fakeSu(t, pw))
	client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	r, err := NewShellRunner(client, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestShellRunnerRoot(t *testing.T) {
	r := rootedRunner(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := r.Root(ctx, "su -", "Password: ", func() []byte { return []byte("rootpw") }); err != nil {
		t.Fatalf("root: %v", err)
	}
	var out bytes.Buffer
	if code, err := r.Run(ctx, "id -u", &out); err != nil || code != 0 || out.String() != "0\n" {
		t.Fatalf("id after root: %q code %d err %v", out.String(), code, err)
	}
}

func TestShellRunnerRootRefusedKeepsLoginUser(t *testing.T) {
	r := rootedRunner(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := r.Root(ctx, "su -", "Password: ", func() []byte { return []byte("wrong") }); !errors.Is(err, ErrElevateRefused) {
		t.Fatalf("wrong password: %v", err)
	}
	// The shell is usable again, still as the login user.
	var out bytes.Buffer
	if code, err := r.Run(ctx, "id -u", &out); err != nil || code != 0 || out.String() == "0\n" {
		t.Fatalf("shell after refusal: %q code %d err %v", out.String(), code, err)
	}
}

func TestShellRunnerRootNoPassword(t *testing.T) {
	r := rootedRunner(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Root(ctx, "su -", "Password: ", nil); !errors.Is(err, ErrElevateNoPassword) {
		t.Fatalf("no password: %v", err)
	}
	if err := r.Root(ctx, "su -", "Password: ", func() []byte { return nil }); !errors.Is(err, ErrElevateNoPassword) {
		t.Fatalf("empty password: %v", err)
	}
}

func TestShellRunnerRootNoPrompt(t *testing.T) {
	r := rootedRunner(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.Root(ctx, "su -", "Not-the-prompt:", func() []byte { return []byte("rootpw") }); !errors.Is(err, ErrElevateNoPrompt) {
		t.Fatalf("no prompt: %v", err)
	}
}
