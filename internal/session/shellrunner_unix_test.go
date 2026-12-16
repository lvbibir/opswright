//go:build !windows

package session

import (
	"bytes"
	"context"
	"errors"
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

// ptyShell is sshtest's shell hook running a real /bin/bash on a pty, so the
// runner meets a shell with the echo, prompt and Ctrl-C a bastion gives.
func ptyShell(ch ssh.Channel, _ sshtest.PTY, resize <-chan sshtest.PTY) int {
	ptmx, err := pty.Start(exec.Command("/bin/bash"))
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

func shellRunnerFor(t *testing.T) *ShellRunner {
	t.Helper()
	srv := server(t)
	srv.Shell = ptyShell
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

func TestShellRunnerRun(t *testing.T) {
	r := shellRunnerFor(t)
	ctx := context.Background()

	var out bytes.Buffer
	if code, err := r.Run(ctx, "echo hi", &out); err != nil || code != 0 || out.String() != "hi\n" {
		t.Fatalf("echo: %q code %d err %v", out.String(), code, err)
	}
	out.Reset()
	if code, err := r.Run(ctx, "false", &out); err != nil || code != 1 || out.Len() != 0 {
		t.Fatalf("false: %q code %d err %v", out.String(), code, err)
	}
	out.Reset()
	if code, err := r.Run(ctx, "printf 'a\\nb\\n'", &out); err != nil || code != 0 || out.String() != "a\nb\n" {
		t.Fatalf("multi: %q code %d err %v", out.String(), code, err)
	}
}

// TestShellRunnerKeepsHistoryEmpty: the shell the runner types into does
// not keep what it types in the account's history file. An elevated root
// shell runs the monitor's script through the runner, and it must not
// reach the root's history.
func TestShellRunnerKeepsHistoryEmpty(t *testing.T) {
	type shellCase struct {
		name string
		bin  string
		args []string
		rc   string
	}
	cases := []shellCase{{"bash", "/bin/bash", []string{"--norc", "--noprofile", "-i"}, ""}}
	if zsh, err := exec.LookPath("zsh"); err == nil {
		cases = append(cases,
			shellCase{"zsh", zsh, []string{"-i"}, "HISTSIZE=100\nSAVEHIST=100\n"},
			shellCase{"zsh-incappend", zsh, []string{"-i"}, "HISTSIZE=100\nSAVEHIST=100\nsetopt incappendhistory sharehistory\n"},
			shellCase{"zsh-nounset", zsh, []string{"-i"}, "HISTSIZE=100\nSAVEHIST=100\nsetopt nounset\n"},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			hist := filepath.Join(home, ".history")
			zdot := t.TempDir()
			if tc.rc != "" {
				if err := os.WriteFile(filepath.Join(zdot, ".zshrc"), []byte(tc.rc), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := append(os.Environ(), "HOME="+home, "HISTFILE="+hist, "HISTSIZE=100", "HISTFILESIZE=100", "ZDOTDIR="+zdot)
			// Control: the same shell, without the runner's preamble, does
			// write a command to its history file.
			ctrlHist := filepath.Join(home, ".control_history")
			ctrl := exec.Command(tc.bin, tc.args...)
			ctrl.Env = append(append([]string(nil), env...), "HISTFILE="+ctrlHist)
			ptmx, err := pty.Start(ctrl)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(ptmx, "echo __opswright_history_control__\nexit\n"); err != nil {
				ptmx.Close()
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, ptmx)
			ptmx.Close()
			if err := ctrl.Wait(); err != nil {
				t.Fatalf("control shell: %v", err)
			}
			if data, err := os.ReadFile(ctrlHist); err != nil || !strings.Contains(string(data), "__opswright_history_control__") {
				t.Fatalf("control fixture wrote no history: err %v data %q", err, data)
			}
			srv := server(t)
			srv.Shell = func(ch ssh.Channel, _ sshtest.PTY, resize <-chan sshtest.PTY) int {
				cmd := exec.Command(tc.bin, tc.args...)
				cmd.Env = env
				ptmx, err := pty.Start(cmd)
				if err != nil {
					return 127
				}
				go func() {
					for p := range resize {
						pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)})
					}
				}()
				go func() {
					_, _ = io.Copy(ptmx, ch)
					_ = ptmx.Close()
				}()
				_, _ = io.Copy(ch, ptmx)
				_ = ptmx.Close()
				_ = cmd.Wait()
				return 0
			}
			client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { client.Close() })
			r, err := NewShellRunner(client, 80, 24)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			const body = "sh -s -- 2 <<'__probe__'\necho __opswright_history_probe__\n__probe__"
			if code, err := r.Run(context.Background(), body, nil); err != nil || code != 0 {
				t.Fatalf("run: code %d err %v", code, err)
			}
			// Ending the shell is when it writes its history.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := r.Run(ctx, "exit", nil); errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("shell did not exit")
			}
			data, err := os.ReadFile(hist)
			if err != nil && !os.IsNotExist(err) {
				t.Fatalf("read history: %v", err)
			}
			s := string(data)
			if tc.name == "zsh-incappend" {
				for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
					if line == "" {
						continue
					}
					if line != "unset HISTFILE 2>/dev/null" && !strings.HasSuffix(line, ";unset HISTFILE 2>/dev/null") {
						t.Fatalf("history kept unexpected line %q: %q", line, s)
					}
				}
			} else if strings.TrimSpace(s) != "" {
				t.Fatalf("history kept the runner's command: %q", s)
			}
		})
	}
}

func TestShellRunnerCancelLeavesItClean(t *testing.T) {
	r := shellRunnerFor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := r.Run(ctx, "sleep 30", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel: %v", err)
	}
	var out bytes.Buffer
	if code, err := r.Run(context.Background(), "echo after", &out); err != nil || code != 0 || out.String() != "after\n" {
		t.Fatalf("after cancel: %q code %d err %v", out.String(), code, err)
	}
}
