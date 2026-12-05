package app

import (
	"testing"

	"github.com/lvbibir/opswright/internal/ai/agent"
	"github.com/lvbibir/opswright/internal/ai/policy"
	"github.com/lvbibir/opswright/internal/session"
)

// TestAITerminalMode: an SSH host's assistant turned to the terminal goes
// on with the terminal's tools, its lines graded as root's while the
// terminal runs as root, and back on its own channels when turned off.
func TestAITerminalMode(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "web", "127.0.0.1")
	a.newModel = func(*conn) agent.Streamer { return echoModel{} }
	id, err := a.OpenAI(h.ID, openAt{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := a.conns[id]
	if err := a.ensureAI(c); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.ai.tools.(*hostTools); !ok || c.ai.target != agent.TargetSSH {
		t.Fatalf("tools %T target %v", c.ai.tools, c.ai.target)
	}
	sess := c.ai.sess
	c.ai.running = true
	a.SetAITerminal(id, true)
	if c.ai.inTerm {
		t.Fatal("switched during a turn")
	}
	c.ai.running = false
	a.SetAITerminal(id, true)
	if err := a.ensureAI(c); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.ai.tools.(*termTools); !ok || c.ai.target != agent.TargetSSHTerminal || c.ai.sess == sess {
		t.Fatalf("in the terminal: tools %T target %v", c.ai.tools, c.ai.target)
	}
	ls := policy.Action{Where: policy.Remote, Tool: "terminal_send", Command: "ls /root"}
	eng := aiEngine(c)
	if g := eng.Classify(ls, policy.Scope{}); g.Risk != policy.RiskReadOnly {
		t.Fatalf("as the login user: %v", g.Risk)
	}
	c.ai.user.root.Store(true)
	if g := eng.Classify(ls, policy.Scope{}); g.Risk != policy.RiskMedium {
		t.Fatalf("as root: %v", g.Risk)
	}
	a.SetAITerminal(id, false)
	if err := a.ensureAI(c); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.ai.tools.(*hostTools); !ok || c.ai.target != agent.TargetSSH || aiEngine(c) != nil {
		t.Fatalf("back: tools %T target %v", c.ai.tools, c.ai.target)
	}
}

// TestNoteTermUser: a read is kept for the terminal it was of, a read of
// a terminal since left or reconnected is not, and probeTries reads in a
// row finding no shell stop the reads.
func TestNoteTermUser(t *testing.T) {
	s := &session.Session{}
	state := &aiState{}
	st := &state.user
	st.of, st.conn, st.busy = s, 1, true
	a, _ := newTestApp(t)
	root := session.TermUser{LoginUID: 1000, Login: "ops", UID: 0, Name: "root"}
	a.noteTermUser(state, s, 2, root, nil)
	if st.ok || !st.busy {
		t.Fatal("kept a read of another connect")
	}
	a.noteTermUser(state, s, 1, root, nil)
	if !st.ok || st.busy || !st.root.Load() || switchedTo(&conn{ai: state}) != "root" {
		t.Fatalf("not kept: %+v", st.u)
	}
	a.noteTermUser(state, s, 1, session.TermUser{LoginUID: 1000, UID: 1000}, nil)
	if st.root.Load() || switchedTo(&conn{ai: state}) != "" {
		t.Fatal("back to the login user still root")
	}
	for range probeTries {
		if st.none.Load() {
			t.Fatal("stopped early")
		}
		a.noteTermUser(state, s, 1, session.TermUser{}, session.ErrNoUser)
	}
	if !st.none.Load() {
		t.Fatal("reads go on without a shell")
	}
	if userName(session.TermUser{UID: 1001}) != "uid 1001" {
		t.Fatal("a user without a name")
	}
}

// TestAssistantReachesTermUser: the assistant runs as the linked
// terminal's user by itself only where that user is root and as_root is
// there to reach it, so the banner that offers the terminal instead is not
// shown there; a terminal switched to any other user keeps it.
func TestAssistantReachesTermUser(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "web", "127.0.0.1")
	h.User, h.TerminalSu = "sysadm", true
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	cn := &conn{host: h, ai: &aiState{}}
	if a.assistantReachesTermUser(cn) {
		t.Fatal("a terminal whose user was never read")
	}
	// sysadm logged in, and switched the terminal to app.
	cn.ai.user.ok, cn.ai.user.u = true, session.TermUser{LoginUID: 1000, Login: "sysadm", UID: 1000, Name: "app"}
	if a.assistantReachesTermUser(cn) {
		t.Fatal("a terminal switched to another user")
	}
	// The same login, elevated to root by Opswright itself.
	cn.ai.user.u = session.TermUser{LoginUID: 1000, Login: "sysadm", UID: 0, Name: "root"}
	if !a.assistantReachesTermUser(cn) {
		t.Fatal("a terminal that became root on a host whose own terminals do")
	}
	h.TerminalSu = false
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	if a.assistantReachesTermUser(cn) {
		t.Fatal("a host whose terminals do not become root")
	}
	// A root login runs as root already, and is refused as_root.
	h.TerminalSu, h.User = true, "root"
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	cn.ai.user.u = session.TermUser{LoginUID: 0, Login: "root", UID: 0, Name: "root"}
	if a.assistantReachesTermUser(cn) {
		t.Fatal("as_root is refused where the login user is root already")
	}
	h.User = "sysadm"
	if _, err := a.store.Update(h); err != nil {
		t.Fatal(err)
	}
	cn.ai.user.u = session.TermUser{LoginUID: 1000, Login: "sysadm", UID: 0, Name: "root"}
	a.LockApp()
	if a.assistantReachesTermUser(cn) {
		t.Fatal("a store that holds the password is locked")
	}
}
