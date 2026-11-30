package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrElevateNoPassword reports that no su password was available, so
// nothing was typed and the shell was left as the login user's.
var ErrElevateNoPassword = errors.New("session: no su password is saved for this host")

// ErrElevateNoPrompt reports that the shell never printed the password
// prompt, so nothing was typed.
var ErrElevateNoPrompt = errors.New("session: su's password prompt did not appear")

// ErrElevateRefused reports that the shell did not become root: su
// refused the password, or answered its own prompt some other way.
var ErrElevateRefused = errors.New("session: su did not make the shell root")

// Root makes the runner's shell root: it types cmd (e.g. "su -") into the
// shell, answers the password prompt with password once, quiets the root
// shell again, and checks with id that the shell really runs as root.
//
// cmd must be a program that reads one line from the terminal, with
// nothing typed behind it: anything after it would be taken as the
// password. It is typed into the shell, so it reaches no user's terminal.
//
// password is read when Root runs, so an edit, or an unlock since, takes
// effect; a nil password, or an empty one, types none and fails with
// ErrElevateNoPassword. prompt is what the shell prints while it waits,
// Host.SuPrompt(). A shell that never asks fails with ErrElevateNoPrompt,
// and one that does not become root with ErrElevateRefused. When it
// returns nil the shell runs every command as root.
func (r *ShellRunner) Root(ctx context.Context, cmd, prompt string, password func() []byte) error {
	pass := []byte(nil)
	if password != nil {
		pass = password()
	}
	if len(pass) == 0 {
		return ErrElevateNoPassword
	}
	defer clear(pass)
	if _, err := io.WriteString(r.in, cmd+"\n"); err != nil {
		return err
	}
	if err := r.awaitPrompt(ctx, prompt); err != nil {
		return err
	}
	answer := append(append([]byte(nil), pass...), '\n')
	_, err := r.in.Write(answer)
	clear(answer)
	if err != nil {
		return err
	}
	// The password was typed once, at the prompt the shell printed. The
	// login shell su starts is quieted again like a fresh one, and asked
	// who it is, so a password su refused is not mistaken for root.
	if err := r.ready(); err != nil {
		return err
	}
	var who bytes.Buffer
	code, err := r.Run(ctx, "id -u", &who)
	if err != nil {
		return err
	}
	if code != 0 || strings.TrimSpace(who.String()) != "0" {
		return ErrElevateRefused
	}
	return nil
}

// awaitPrompt waits for what the shell printed to end with prompt, the
// way the terminal sees it, and drops everything before it.
func (r *ShellRunner) awaitPrompt(ctx context.Context, prompt string) error {
	cut := func(p []byte) ([]byte, []byte, bool) {
		if suPromptMatch(string(ansiSeq.ReplaceAll(p, nil)), prompt) {
			return p, nil, true
		}
		return nil, nil, false
	}
	if _, err := r.wait(ctx, cut); err != nil {
		return fmt.Errorf("%w: %v", ErrElevateNoPrompt, err)
	}
	return nil
}
