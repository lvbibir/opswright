package app

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/lvbibir/opswright/internal/assets"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/session"
	"golang.org/x/crypto/ssh"
)

// The panels that read a host's commands — the monitor, the process usage
// and Docker — read them as root when the host elevates (Host.TerminalSu):
// through a shell of their own, made root with the host's su password,
// since su reads that password from a terminal an exec channel has none
// of. The monitor's command runs for as long as its pane shows, so it has
// a shell of its own; the usage panel and Docker, which read again and
// again, share another, which they take turns on.
//
// Those shells are opened on a connection of the panels' own, not on the
// one of the terminal they read: a server that does not take the tag of a
// terminal's shell finds it as the one terminal session of its connection,
// and a second one on it would hide it.
//
// A host that cannot be read as root — no su password saved, a locked
// store, a password su refused — is read as the login user, as it was, and
// su is not asked again on that connection.

// toolRoots are the root shells of one host.
type toolRoots struct {
	mu     sync.Mutex
	stream *toolRootRunner // the monitor's shell
	shared *toolRootRunner // the usage panel's and Docker's shell
	failed bool            // su could not make a shell root: read as the login user
	// prompt is the su prompt the shells were made for: one made for
	// another is closed when the host's prompt changes.
	prompt string
}

// toolElevateTTL bounds how stale the answer about a host's su password
// may be. The store is decrypted whole to answer it, which is too much to
// do on every frame; a password saved or removed, or a store locked or
// unlocked, takes effect within it (or at once, where forgetToolElevates
// says so).
const toolElevateTTL = 2 * time.Second

// toolElevate is what toolElevates last found for a host, and when.
type toolElevate struct {
	ok bool
	at time.Time
}

// toolElevates reports whether the panels read h as root: an SSH host
// whose terminals become root as they start (Host.TerminalSu), with a su
// password saved for it in a store that is unlocked. A login user that is
// root already needs none of this, and a connection whose exec channel its
// gateway refuses runs no panel command at all.
func (a *App) toolElevates(h assets.Host) bool {
	if !h.SSH() || !h.TerminalSu || h.User == "root" || !a.gatewayExecChannel(h) {
		return false
	}
	now := time.Now()
	a.rootsMu.Lock()
	known, cached := a.elevates[h.ID]
	a.rootsMu.Unlock()
	if cached && now.Sub(known.at) < toolElevateTTL {
		return known.ok
	}
	// A locked store answers ErrLocked, which is no: the panels read as
	// the login user until it is unlocked.
	ok, err := a.kc.Exists(keychain.HostElevate(h.ID))
	ok = err == nil && ok
	a.rootsMu.Lock()
	if a.elevates == nil {
		a.elevates = map[string]toolElevate{}
	}
	a.elevates[h.ID] = toolElevate{ok: ok, at: now}
	a.rootsMu.Unlock()
	return ok
}

// forgetToolElevates drops what is remembered about the su passwords of
// the hosts, for the paths that save or remove one: they are asked again
// at once. Without an id, everything is forgotten.
func (a *App) forgetToolElevates(ids ...string) {
	a.rootsMu.Lock()
	defer a.rootsMu.Unlock()
	if len(ids) == 0 {
		a.elevates = nil
		return
	}
	for _, id := range ids {
		delete(a.elevates, id)
	}
}

// toolRunner is the runner the panels read h through: a root shell of its
// own where h elevates, nil when it does not or when su has failed on this
// host's connection. stream asks for the monitor's shell, which no other
// panel shares; c is the terminal the panel reads, whose typed secrets the
// panels' own connection logs in with. It runs on the UI thread and opens
// nothing: the connection and the shell are opened by the first command
// run through it.
func (a *App) toolRunner(h assets.Host, c *conn, stream bool) session.Runner {
	if !a.toolElevates(h) {
		return nil
	}
	key := a.poolKey(h)
	a.rootsMu.Lock()
	roots := a.roots[key]
	if roots == nil {
		if a.roots == nil {
			a.roots = map[string]*toolRoots{}
		}
		roots = &toolRoots{}
		a.roots[key] = roots
	}
	a.rootsMu.Unlock()

	roots.mu.Lock()
	defer roots.mu.Unlock()
	if roots.failed {
		return nil
	}
	if roots.prompt != h.SuPrompt() {
		// Made for another prompt: these would wait for one the host no
		// longer prints.
		closeToolRoots(roots.stream, roots.shared)
		roots.stream, roots.shared = nil, nil
		roots.prompt = h.SuPrompt()
	}
	slot := &roots.shared
	if stream {
		slot = &roots.stream
	}
	if *slot == nil {
		id := h.ID
		root := session.NewRootRunnerOn(func(ctx context.Context) (*ssh.Client, func(), error) {
			return a.toolClient(ctx, h, c)
		}, elevateCommand, h.SuPrompt(), func() []byte {
			b, err := a.kc.Get(keychain.HostElevate(id))
			if err != nil {
				return nil
			}
			return b
		})
		*slot = &toolRootRunner{roots: roots, root: root}
	}
	return *slot
}

// toolClient is a connection of the panels' own for h, through the pool:
// what the panels and the files panes run as root on. A terminal's own
// connection is left as it was, with the one terminal session a server
// that does not take a terminal's tag looks for. The caller lets it go
// with release; it must not be called on the UI thread, as it dials.
func (a *App) toolClient(ctx context.Context, h assets.Host, c *conn) (*ssh.Client, func(), error) {
	cfg := a.hostConfig(h, c, func(ctx context.Context) (session.Credentials, error) {
		return a.credentials(c, h)
	})
	cfg.Key = a.poolKey(h) + "|toolroot"
	return a.pool.Acquire(ctx, cfg.Key, cfg)
}

// toolRootRunner reads through a root shell, and notes it when su has
// failed: the panels then read as the login user instead of asking again.
type toolRootRunner struct {
	roots *toolRoots
	root  *session.RootRunner
}

func (r *toolRootRunner) Run(ctx context.Context, script string, args []string, stdout, stderr io.Writer) error {
	err := r.root.Run(ctx, script, args, stdout, stderr)
	if r.root.Failed() != nil {
		r.roots.fail()
	}
	return err
}

func (r *toolRootRunner) Same(o session.Runner) bool {
	p, ok := o.(*toolRootRunner)
	return ok && p.root == r.root
}

// fail ends this host's root shells and gives up on them: su is not asked
// again, and the panels read as the login user. A host whose shells are
// ended for any other reason is dropped from the map by pruneToolRoots.
func (r *toolRoots) fail() {
	r.mu.Lock()
	r.failed = true
	stream, shared := r.stream, r.shared
	r.stream, r.shared = nil, nil
	r.mu.Unlock()
	closeToolRoots(stream, shared)
}

func closeToolRoots(runs ...*toolRootRunner) {
	for _, r := range runs {
		if r != nil {
			r.root.Close()
		}
	}
}

// pruneToolRoots closes the root shells of the hosts no terminal is
// connected to any more. It runs on the UI thread.
func (a *App) pruneToolRoots() {
	live := map[string]bool{}
	hosts := map[string]bool{}
	for _, cn := range a.conns {
		if cn != nil && cn.s != nil && cn.s.Status().State == session.Connected {
			h := a.liveHost(cn.host)
			live[a.poolKey(h)], hosts[h.ID] = true, true
		}
	}
	a.rootsMu.Lock()
	var gone []*toolRoots
	for key, roots := range a.roots {
		if !live[key] {
			gone = append(gone, roots)
			delete(a.roots, key)
		}
	}
	for id := range a.elevates {
		if !hosts[id] {
			delete(a.elevates, id)
		}
	}
	a.rootsMu.Unlock()
	for _, roots := range gone {
		roots.fail()
	}
}

// closeToolRoots ends every root shell, the app closing.
func (a *App) closeToolRoots() {
	a.rootsMu.Lock()
	all := a.roots
	a.roots = nil
	a.rootsMu.Unlock()
	for _, roots := range all {
		roots.fail()
	}
}
