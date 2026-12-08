package sftpsvc

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// fakeRoot is the root shell's terminal, read in the steps given, and the
// stdin the handshake answers on.
func fakeRoot(t *testing.T, steps ...string) (io.Reader, *bytes.Buffer) {
	t.Helper()
	var stdin bytes.Buffer
	readers := make([]io.Reader, len(steps))
	for i, s := range steps {
		readers[i] = strings.NewReader(s)
	}
	return io.MultiReader(readers...), &stdin
}

func rootAuthOf(password string) *rootAuth {
	return &rootAuth{prompt: "Password: ", password: func() []byte { return []byte(password) }}
}

func TestRootHandshakeAnswersPrompt(t *testing.T) {
	// The prompt arrives split across reads.
	out, stdin := fakeRoot(t, "Pass", "word: ", "\n["+rootReadyMark+"]\n")
	if err := rootHandshake(out, stdin, rootAuthOf("secret")); err != nil {
		t.Fatal(err)
	}
	typed := stdin.String()
	if !strings.HasPrefix(typed, "stty -echo 2>/dev/null\n"+rootLine+"\n") {
		t.Fatalf("typed %q", typed)
	}
	// The password is the last thing typed: a second prompt has nothing
	// to take for one.
	if !strings.HasSuffix(typed, "\nsecret\n") {
		t.Fatalf("password typed %q", typed)
	}
}

func TestRootHandshakeNoPassword(t *testing.T) {
	out, stdin := fakeRoot(t, "Password: ")
	if err := rootHandshake(out, stdin, rootAuthOf("")); !errors.Is(err, ErrRootPassword) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(stdin.String(), "secret") {
		t.Fatalf("a password was typed: %q", stdin.String())
	}
}

func TestRootHandshakeWrongPassword(t *testing.T) {
	out, stdin := fakeRoot(t, "Password: ", "\nsu: Authentication failure\nPassword: ")
	if err := rootHandshake(out, stdin, rootAuthOf("wrong")); !errors.Is(err, ErrRootPassword) {
		t.Fatalf("err = %v", err)
	}
	if strings.Count(stdin.String(), "wrong") != 1 {
		t.Fatalf("password typed %q, want once", stdin.String())
	}
	if !strings.HasSuffix(stdin.String(), "\nwrong\n") {
		t.Fatalf("something was typed after the password: %q", stdin.String())
	}
}

func TestRootHandshakeNotRoot(t *testing.T) {
	out, stdin := fakeRoot(t, "Password: ", "\n["+rootNotRootMark+"]\n")
	err := rootHandshake(out, stdin, rootAuthOf("secret"))
	if !errors.Is(err, ErrRoot) || strings.Contains(err.Error(), "no sftp-server") {
		t.Fatalf("err = %v", err)
	}
}

func TestRootHandshakeNoServer(t *testing.T) {
	out, stdin := fakeRoot(t, "Password: ", "\n["+rootNoServerMark+"]\n")
	if err := rootHandshake(out, stdin, rootAuthOf("secret")); !errors.Is(err, ErrRootNoServer) || !errors.Is(err, ErrRoot) {
		t.Fatalf("err = %v", err)
	}
}

func TestRootHandshakeNoPrompt(t *testing.T) {
	// A shell that never asks for a password never gets the command that
	// starts the server; what the terminal said is not passed on, as the
	// password may be in it.
	out, stdin := fakeRoot(t, "su: must be run from a terminal\n")
	err := rootHandshake(out, stdin, rootAuthOf("secret"))
	if !errors.Is(err, ErrRoot) || strings.Contains(err.Error(), "must be run from a terminal") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(stdin.String(), "secret") {
		t.Fatalf("a password was typed: %q", stdin.String())
	}
}

func TestRootHandshakeTerminalNotRaw(t *testing.T) {
	// A terminal stty could not make raw would mangle the protocol: the
	// server says so instead of starting.
	out, stdin := fakeRoot(t, "Password: ", "\n["+rootNotRawMark+"]\n")
	err := rootHandshake(out, stdin, rootAuthOf("secret"))
	if !errors.Is(err, ErrRoot) || !strings.Contains(err.Error(), "raw") {
		t.Fatalf("err = %v", err)
	}
}

// TestRootCommandHoldsNoMark: the command typed into the shell holds the
// marks in variables, so that its echo is never taken for one.
func TestRootCommandHoldsNoMark(t *testing.T) {
	for _, mark := range []string{rootReadyMark, rootNoServerMark, rootNotRootMark} {
		if strings.Contains(rootCommand, "["+mark+"]") {
			t.Fatalf("the command holds the mark %q", mark)
		}
	}
}
