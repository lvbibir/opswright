package app

import (
	"context"
	"errors"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/locales"
	"golang.org/x/crypto/ssh"
)

// elevateCommand is what a host's terminals run to become root
// (Host.TerminalSu). It is a login shell, so it starts in the target
// user's home: the cd to the terminal's folder is typed after it, not
// before.
const elevateCommand = "su -"

// elevateOptions is how the terminals of h become root as their shell
// starts, nil when they do not: Host.TerminalSu is off, the login user is
// root already, or no password is saved. A locked store, and a host
// without a password, leave the terminal as the login user's, as it is.
//
// It is asked for as each shell starts, so an edit, or an unlock since,
// takes effect: a pane made while the store was locked elevates once it
// is unlocked. The server's processes are read only when the connection
// may run commands of its own (gatewayExecChannel): through a gateway
// that serves the terminal and nothing else they are not, and the shell
// goes on without the elevation rather than typing a password at a
// prompt that may not be su's.
func (a *App) elevateOptions(h assets.Host) *session.Elevate {
	if !h.TerminalSu || h.User == "root" {
		return nil
	}
	if ok, err := a.kc.Exists(keychain.HostElevate(h.ID)); err != nil || !ok {
		return nil
	}
	id, host := h.ID, h.Label()
	return &session.Elevate{
		Command: elevateCommand,
		Prompt:  h.SuPrompt(),
		Probe:   a.gatewayExecChannel(h),
		Password: func() []byte {
			b, err := a.kc.Get(keychain.HostElevate(id))
			if err != nil {
				return nil
			}
			return b
		},
		Failed: func(reason string) {
			a.post(func() {
				a.toast(func(m locales.Messages) ui.Toast {
					return ui.Toast{Title: m.ElevateFailed(host, elevateReason(m, reason)), Type: "error"}
				})
			})
		},
	}
}

// elevateReason says why a host's terminals did not become root, as the
// session reported it.
func elevateReason(m locales.Messages, reason string) string {
	switch reason {
	case "password":
		return m.ElevateNoPassword()
	case "timeout":
		return m.ElevateNoPrompt()
	case "not-su":
		return m.ElevateNotSu()
	}
	return m.ElevateRefused()
}

// manualElevate runs su - in cn's terminal when the user asks for it from
// the menu. The host's saved su password answers the prompt when it comes,
// with no timeout; without one only su - is typed, once.
func (a *App) manualElevate(cn *conn) {
	if cn == nil || cn.s == nil {
		return
	}
	e := a.elevateOptions(cn.host)
	if e == nil {
		e = &session.Elevate{Command: elevateCommand}
	}
	_ = cn.s.ManualElevate(e)
}

// The errors an agent reads when it asks to run as root and cannot. They
// go to the agent's own words, not the interface's: the agent, not the
// user, is who acts on them, so they are not localized.
var (
	errAgentElevateRoot     = errors.New("this host's login user is root already, so commands run as root without elevation")
	errAgentElevateNoPass   = errors.New("no su password is saved for this host; ask the user to turn on \"Login as root\" with a su password for it in Opswright")
	errAgentElevateNoSSH    = errors.New("only SSH hosts can run as root")
	errAgentElevateNoPrompt = errors.New("su's password prompt did not appear; ask the user to check the prompt this host prints")
	errAgentElevateRefused  = errors.New("su refused the password; ask the user to check the saved su password")
	errAgentElevateLocked   = errors.New("the secret store is locked; ask the user to unlock Opswright")
)

// agentElevate reports whether AI agents may run commands on h as root:
// nil when they may, and otherwise the error to hand the agent. Elevation
// reuses the host's own su password (Host.TerminalSu, keychain.HostElevate),
// so there is no separate per-agent switch; a host whose login user is
// root already runs as root without it. The host has to say its own
// terminals become root as well: a password entry left behind by a failed
// rollback, an old version or an edited store grants nothing on its own.
// It needs no connection.
func (a *App) agentElevate(h assets.Host) error {
	if !h.SSH() {
		return errAgentElevateNoSSH
	}
	if h.User == "root" {
		return errAgentElevateRoot
	}
	if !h.TerminalSu {
		return errAgentElevateNoPass
	}
	ok, err := a.kc.Exists(keychain.HostElevate(h.ID))
	switch {
	case errors.Is(err, keychain.ErrLocked):
		return errAgentElevateLocked
	case err != nil:
		return err
	case !ok:
		return errAgentElevateNoPass
	}
	return nil
}

// agentElevateErr names what an elevation attempt hit, as the agent reads
// it. An unknown failure is passed through as it is.
func agentElevateErr(err error) error {
	switch {
	case errors.Is(err, session.ErrElevateNoPassword):
		return errAgentElevateNoPass
	case errors.Is(err, session.ErrElevateNoPrompt):
		return errAgentElevateNoPrompt
	case errors.Is(err, session.ErrElevateRefused):
		return errAgentElevateRefused
	case errors.Is(err, keychain.ErrLocked):
		return errAgentElevateLocked
	}
	return err
}

// openRootShell opens a shell of its own on client and makes it root with
// h's saved su password, so the agent's commands run as root. The caller
// has already checked h with agentElevate; what is left is su itself, and
// a password it refused is named the way the agent reads it. The returned
// runner runs one command at a time; release closes the shell and nothing
// else.
func (a *App) openRootShell(ctx context.Context, client *ssh.Client, h assets.Host) (commandRunner, func(), error) {
	r, err := session.NewShellRunner(client, shellCols, shellRows)
	if err != nil {
		return nil, nil, err
	}
	id := h.ID
	err = r.Root(ctx, elevateCommand, h.SuPrompt(), func() []byte {
		b, err := a.kc.Get(keychain.HostElevate(id))
		if err != nil {
			return nil
		}
		return b
	})
	if err != nil {
		r.Close()
		return nil, nil, agentElevateErr(err)
	}
	return shellCommandRunner{r}, func() { r.Close() }, nil
}
