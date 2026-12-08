//go:build !windows

package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// rootClient is an SSH connection whose shell finds the fake su and id of
// fakeSu on its PATH.
func rootClient(t *testing.T, pw string) *ssh.Client {
	t.Helper()
	srv := server(t)
	srv.Shell = ptyShellOnPath(fakeSu(t, pw))
	client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func rootRunnerFor(t *testing.T, pw string) *RootRunner {
	t.Helper()
	r := NewRootRunner(rootClient(t, pw), "su -", "Password: ", func() []byte { return []byte(pw) })
	t.Cleanup(func() { r.Close() })
	return r
}

// TestRootRunnerSplitsStreams: the script's stdout and stderr stay apart
// though the shell's pty joins them, its args are its $1 …, and the status
// it left is the one ExitStatus reads.
func TestRootRunnerSplitsStreams(t *testing.T) {
	r := rootRunnerFor(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	err := r.Run(ctx, "id -u; echo \"$1\"; echo oops >&2; exit 3", []string{"hi"}, &out, &errb)
	var status *StatusError
	if !errors.As(err, &status) || status.Code != 3 {
		t.Fatalf("err = %v", err)
	}
	if ExitStatus(err) != 3 {
		t.Fatalf("ExitStatus = %d", ExitStatus(err))
	}
	if got := out.String(); got != "0\nhi\n" {
		t.Fatalf("stdout = %q", got)
	}
	if got := strings.TrimSpace(errb.String()); got != "oops" {
		t.Fatalf("stderr = %q", got)
	}
	// The shell stays for the next command.
	out.Reset()
	errb.Reset()
	if err := r.Run(ctx, "echo again", nil, &out, &errb); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if out.String() != "again\n" || strings.TrimSpace(errb.String()) != "" {
		t.Fatalf("second run: stdout %q stderr %q", out.String(), errb.String())
	}
}

// TestRootRunnerKeepsShellQuiet: what the shell prints for itself, and
// what a script writes to stderr, never reaches the script's stdout.
func TestRootRunnerKeepsShellQuiet(t *testing.T) {
	r := rootRunnerFor(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	if err := r.Run(ctx, "echo out; echo 'a b' >&2; :", nil, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if out.String() != "out\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if got := strings.TrimSpace(errb.String()); got != "a b" {
		t.Fatalf("stderr = %q", got)
	}
}

// TestRootRunnerStreams: a command that prints as it goes is read as it
// goes, and a cancelled one ends.
func TestRootRunnerStreams(t *testing.T) {
	r := rootRunnerFor(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	printed := make(chan string, 8)
	out := writerFunc(func(p []byte) (int, error) {
		printed <- string(p)
		return len(p), nil
	})
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx, "echo one; sleep 30; echo two", nil, out, nil) }()
	select {
	case s := <-printed:
		if !strings.Contains(s, "one") {
			t.Fatalf("printed %q", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing printed while the command runs")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// TestRootRunnerRefused: a password su refuses is not typed again.
func TestRootRunnerRefused(t *testing.T) {
	r := NewRootRunner(rootClient(t, "rootpw"), "su -", "Password: ", func() []byte { return []byte("wrong") })
	t.Cleanup(func() { r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := r.Run(ctx, "echo hi", nil, nil, nil)
	if !errors.Is(err, ErrElevateRefused) {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(r.Failed(), ErrElevateRefused) {
		t.Fatalf("Failed = %v", r.Failed())
	}
	if err := r.Run(ctx, "echo hi", nil, nil, nil); !errors.Is(err, ErrElevateRefused) {
		t.Fatalf("second run: %v", err)
	}
}

// TestRootRunnerClosed: a closed runner runs nothing.
func TestRootRunnerClosed(t *testing.T) {
	r := rootRunnerFor(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := r.Run(ctx, "echo hi", nil, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, "echo hi", nil, &out, nil); err == nil {
		t.Fatal("a closed runner ran a command")
	}
}

// fakeSuBash is fakeSu whose root shell is bash: the shell whose readline
// would expand the "!" of a script typed into it.
func fakeSuBash(t *testing.T, pw string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("su", fmt.Sprintf("#!/bin/sh\nprintf 'Password: '\nread -r p\n"+
		"[ \"$p\" = '%s' ] || { printf 'su: Authentication failure\\n' >&2; exit 1; }\n"+
		"FAKE_ROOT=1; export FAKE_ROOT\nexec /bin/bash --noprofile --norc\n", pw))
	write("id", "#!/bin/sh\n[ -n \"$FAKE_ROOT\" ] && echo 0 || echo 1000\n")
	return dir
}

// TestRootRunnerBashShell: a script typed into a bash root shell keeps its
// "!" (history expansion is off), and its streams stay apart.
func TestRootRunnerBashShell(t *testing.T) {
	srv := server(t)
	srv.Shell = ptyShellOnPath(fakeSuBash(t, "rootpw"))
	client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	r := NewRootRunner(client, "su -", "Password: ", func() []byte { return []byte("rootpw") })
	t.Cleanup(func() { r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	if err := r.Run(ctx, `id -u; case $1 in ""|*[!0-9]*) echo bad ;; *) echo good ;; esac; echo oops >&2`, []string{"7"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "0\ngood\n" {
		t.Fatalf("stdout = %q", got)
	}
	if got := strings.TrimSpace(errb.String()); got != "oops" {
		t.Fatalf("stderr = %q", got)
	}
}

// fakeSuEchoing is fakeSu whose terminal cannot be quieted: its stty does
// nothing, so the shell echoes what is typed into it and turns newlines
// into CRLF, as a shell whose terminal cannot be set does.
func fakeSuEchoing(t *testing.T, pw string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("su", fmt.Sprintf("#!/bin/sh\nprintf 'Password: '\nread -r p\n"+
		"[ \"$p\" = '%s' ] || { printf 'su: Authentication failure\\n' >&2; exit 1; }\n"+
		"FAKE_ROOT=1; export FAKE_ROOT\nexec /bin/bash --noprofile --norc\n", pw))
	write("id", "#!/bin/sh\n[ -n \"$FAKE_ROOT\" ] && echo 0 || echo 1000\n")
	write("stty", "#!/bin/sh\nexit 0\n")
	return dir
}

// echoingRootRunner is a root runner on a shell that echoes what is typed.
func echoingRootRunner(t *testing.T) *RootRunner {
	t.Helper()
	srv := server(t)
	srv.Shell = ptyShellOnPath(fakeSuEchoing(t, "rootpw"))
	client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	r := NewRootRunner(client, "su -", "Password: ", func() []byte { return []byte("rootpw") })
	t.Cleanup(func() { r.Close() })
	return r
}

// TestRootRunnerSurvivesAnEchoingShell: what a terminal sends back of
// what is typed into it is not the script's, and never reaches the
// script's stdout.
func TestRootRunnerSurvivesAnEchoingShell(t *testing.T) {
	r := echoingRootRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	if err := r.Run(ctx, "echo one; echo two >&2", nil, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(out.String(), "\r", ""); got != "one\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	if got := strings.TrimSpace(strings.ReplaceAll(errb.String(), "\r", "")); got != "two" {
		t.Fatalf("stderr = %q", errb.String())
	}
}

// TestRootRunnerMetricsFrame: the monitor's own script reads as frames
// through a root shell that echoes what is typed into it.
func TestRootRunnerMetricsFrame(t *testing.T) {
	r := echoingRootRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan Sample, 4)
	failed := make(chan error, 1)
	dec := &Decoder{}
	out := writerFunc(func(p []byte) (int, error) {
		samples, err := dec.Write(p)
		for _, s := range samples {
			frames <- s
		}
		if err != nil {
			failed <- err
		}
		return len(p), nil
	})
	go func() { failed <- r.Run(ctx, metricsScript, metricsArgs(1, ""), out, nil) }()
	select {
	case <-frames:
	case err := <-failed:
		t.Fatalf("the metrics command ended: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("no frame read")
	}
}

// TestRootRunnerStreamsLineEnds: a line reaches the reader as it is
// printed, its newline with it: the marks are not waited for at the end
// of a line.
func TestRootRunnerStreamsLineEnds(t *testing.T) {
	r := rootRunnerFor(t, "rootpw")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	got := make(chan string, 8)
	out := writerFunc(func(p []byte) (int, error) {
		got <- string(p)
		return len(p), nil
	})
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx, "echo a; sleep 2; echo b", nil, out, nil) }()
	select {
	case s := <-got:
		if !strings.Contains(s, "a\n") {
			t.Fatalf("the first line came without its newline: %q", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing printed while the command runs")
	}
	cancel()
	<-done
}

// fakeSuDead is fakeSu whose root shell is gone as soon as the password
// is typed: su takes it and takes the terminal's shell down with it, as a
// server that never makes a shell root.
func fakeSuDead(t *testing.T, pw string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "su"), []byte(fmt.Sprintf("#!/bin/sh\nprintf 'Password: '\nread -r p\n"+
		"[ \"$p\" = '%s' ] || { printf 'su: Authentication failure\\n' >&2; exit 1; }\nkill -9 \"$PPID\"\nexit 0\n", pw)), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestRootRunnerGivesUpAfterTries: a shell that never comes up once the
// password is typed is asked rootTries times, and then no more: it is
// not asked, with the password, at every read.
func TestRootRunnerGivesUpAfterTries(t *testing.T) {
	srv := server(t)
	srv.Shell = ptyShellOnPath(fakeSuDead(t, "rootpw"))
	client, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: knownAll(t, srv).Callback()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	r := NewRootRunner(client, "su -", "Password: ", func() []byte { return []byte("rootpw") })
	t.Cleanup(func() { r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 1; i <= rootTries; i++ {
		if err := r.Run(ctx, "echo hi", nil, nil, nil); err == nil {
			t.Fatalf("run %d: no error", i)
		}
		if i < rootTries && r.Failed() != nil {
			t.Fatalf("gave up after %d tries", i)
		}
	}
	if r.Failed() == nil {
		t.Fatal("went on asking after the tries ran out")
	}
	if err := r.Run(ctx, "echo hi", nil, nil, nil); r.Failed() == nil || err == nil {
		t.Fatal("asked again after giving up")
	}
}

// writerFunc is an io.Writer that is a function.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestRootScriptHoldsNoMark: what is typed into the shell holds the marks
// in variables, so that its echo is never taken for one.
func TestRootScriptHoldsNoMark(t *testing.T) {
	tag := "t1"
	body := rootScript("echo hi", []string{"a b"}, rootStartMark(tag), rootEndMark(tag), rootDoneMark(tag), "/tmp/.opswright-test.err")
	for _, mark := range []string{rootStartMark(tag), rootEndMark(tag), rootDoneMark(tag)} {
		if strings.Contains(body, "["+mark+"]") {
			t.Fatalf("the typed script holds the mark %q", mark)
		}
	}
	if !strings.Contains(body, "sh -s -- 'a b'") {
		t.Fatalf("args not passed: %q", body)
	}
}
