package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lvbibir/opswright/internal/ai/agent"
	"github.com/lvbibir/opswright/internal/ai/history"
	"github.com/lvbibir/opswright/internal/ai/llm"
	"github.com/lvbibir/opswright/internal/settings"
	"github.com/lvbibir/opswright/locales"
)

// queueStreamModel serves turns on demand: each Stream reports its last user
// message on requests, then waits on release (nil for a normal reply) or ctx.
func queueStreamModel(requests chan<- string, release <-chan error) func(*conn) agent.Streamer {
	return func(*conn) agent.Streamer {
		return steerModel(func(ctx context.Context, req llm.Request, emit func(llm.Event)) (llm.Message, error) {
			last := ""
			if n := len(req.Messages); n > 0 {
				last = req.Messages[n-1].Content
			}
			requests <- last
			select {
			case err := <-release:
				if err != nil {
					return llm.Message{}, err
				}
				return llm.Message{Content: "reply to " + last}, nil
			case <-ctx.Done():
				return llm.Message{}, ctx.Err()
			}
		})
	}
}

// settleAIQueue finishes every running and queued turn through the normal
// runner -> pump -> onAIDone chain, leaving no live runner behind.
func settleAIQueue(t *testing.T, c *conn, pump *dispatchPump, release chan<- error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.ai.running || c.ai.queue.len() > 0 || c.ai.steer != nil {
		if time.Now().After(deadline) {
			t.Fatalf("AI turns did not settle: running=%v queue=%d steer=%v", c.ai.running, c.ai.queue.len(), c.ai.steer != nil)
		}
		select {
		case release <- nil:
		default:
		}
		select {
		case fn := <-pump.work:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
	for {
		select {
		case fn := <-pump.work:
			fn()
		default:
			return
		}
	}
}

func TestAIQueueSendEnqueuesWhileRunning(t *testing.T) {
	a, pump, c := steerApp(t)
	requests := make(chan string, 16)
	release := make(chan error, 32)
	a.newModel = queueStreamModel(requests, release)
	defer settleAIQueue(t, c, pump, release)

	c.ai.input = "first question"
	a.sendAI(c)
	req0 := steerReceive(t, requests)
	if !strings.Contains(req0, "first question") || !c.ai.running {
		t.Fatalf("first turn did not start: %q running=%v", req0, c.ai.running)
	}
	cancelCalled := false
	origCancel := c.ai.cancel
	c.ai.cancel = func() { cancelCalled = true; origCancel() }

	c.ai.input = "queued one"
	c.ai.attach = []*aiAttach{{name: "note.txt", data: []byte("hello")}}
	a.sendAI(c)
	if c.ai.input != "" || len(c.ai.attach) != 0 || c.ai.queue.len() != 1 {
		t.Fatalf("first enqueue did not clear draft: input=%q attach=%d len=%d", c.ai.input, len(c.ai.attach), c.ai.queue.len())
	}

	c.ai.input = "queued two"
	a.sendAI(c)
	s := c.ai
	if s.queue.len() != 2 || s.queue.items[0].input != "queued one" || s.queue.items[1].input != "queued two" {
		t.Fatalf("queue order wrong: %+v", s.queue.items)
	}
	if len(s.queue.items[0].files) != 1 || s.queue.items[0].files[0].name != "note.txt" {
		t.Fatalf("queued attachments lost: %+v", s.queue.items[0].files)
	}
	if s.input != "" || s.attach != nil {
		t.Fatalf("draft not cleared after second enqueue: %q %v", s.input, s.attach)
	}
	if s.steer != nil || s.interrupting {
		t.Fatalf("enqueue started steering: steer=%+v interrupting=%v", s.steer, s.interrupting)
	}
	if !s.running || s.cancel == nil || cancelCalled {
		t.Fatalf("old turn was cancelled: running=%v cancelCalled=%v", s.running, cancelCalled)
	}
	if len(requests) != 0 {
		t.Fatalf("a queued question started its own turn while old turn ran: %d requests", len(requests))
	}
}

func TestAIQueueAutoDequeueKeepsDraftAndAttachGen(t *testing.T) {
	a, pump, c := steerApp(t)
	requests := make(chan string, 16)
	release := make(chan error, 32)
	a.newModel = queueStreamModel(requests, release)
	defer settleAIQueue(t, c, pump, release)

	c.ai.input = "first"
	a.sendAI(c)
	steerReceive(t, requests)
	c.ai.input = "queued-1"
	a.sendAI(c)
	c.ai.input = "queued-2"
	a.sendAI(c)
	if c.ai.queue.len() != 2 {
		t.Fatalf("queue len = %d, want 2", c.ai.queue.len())
	}

	s := c.ai
	s.input = "unsent draft in box"
	s.attach = []*aiAttach{{name: "draft.txt", data: []byte("draft body")}}
	genBefore, attachGenBefore := s.gen, s.attachGen
	keepDraft := a.attachDraft(c)
	if !keepDraft() {
		t.Fatal("attachDraft guard false before dequeue")
	}

	release <- nil
	deadline := time.Now().Add(5 * time.Second)
	for s.queue.len() == 2 {
		if time.Now().After(deadline) {
			t.Fatal("queue head did not auto-dequeue after clean turn completion")
		}
		pump.next(t)
	}
	req1 := steerReceive(t, requests)
	if !strings.Contains(req1, "queued-1") || strings.Contains(req1, "unsent draft") {
		t.Fatalf("second turn asked %q, want dequeued head", req1)
	}
	if s.queue.len() != 1 || s.queue.items[0].input != "queued-2" {
		t.Fatalf("queue after dequeue = %+v", s.queue.items)
	}
	if !s.running || s.turn != 2 {
		t.Fatalf("dequeued turn not running: running=%v turn=%d", s.running, s.turn)
	}
	if s.input != "unsent draft in box" || len(s.attach) != 1 || s.attach[0].name != "draft.txt" {
		t.Fatalf("dequeue overwrote draft: input=%q attach=%+v", s.input, s.attach)
	}
	if s.gen != genBefore || s.attachGen != attachGenBefore {
		t.Fatalf("dequeue bumped generations: gen %d->%d attachGen %d->%d", genBefore, s.gen, attachGenBefore, s.attachGen)
	}
	if !keepDraft() {
		t.Fatal("dequeue invalidated an in-flight attachDraft closure")
	}
}

func TestAIQueueNoAutoDequeueOnErrorPauseCancel(t *testing.T) {
	a, _, _ := steerApp(t)
	cases := []struct {
		name   string
		err    error
		wantPa bool
	}{
		{name: "error", err: errors.New("boom"), wantPa: false},
		{name: "paused", err: agent.ErrPaused, wantPa: true},
		{name: "canceled", err: context.Canceled, wantPa: false},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Synthetic idle-after-turn state with no runner goroutine alive.
			id := 9100 + i
			s := &aiState{provider: "p1", model: "m1", running: true}
			c := &conn{id: id, ai: s}
			c.host.ID = "synthetic-queue-host"
			a.conns[id] = c
			defer delete(a.conns, id)

			s.items = []aiItem{{kind: "user", text: "in-flight question"}}
			if s.queue.add("head-item", nil, a.aiDestOf(c)) != aiQueueOK ||
				s.queue.add("second-item", nil, a.aiDestOf(c)) != aiQueueOK {
				t.Fatal("enqueue failed")
			}
			headPtr := s.queue.items[0]

			a.onAIDone(c.id, tc.err)
			if s.running {
				t.Fatal("onAIDone left state running")
			}
			if s.paused != tc.wantPa {
				t.Fatalf("paused = %v, want %v", s.paused, tc.wantPa)
			}
			if s.queue.len() != 2 || s.queue.items[0] != headPtr || s.queue.items[0].input != "head-item" {
				t.Fatalf("queue changed on unsuccessful completion: len=%d items=%+v", s.queue.len(), s.queue.items)
			}
			if a.consent != nil {
				t.Fatal("onAIDone opened consent for queued message")
			}
		})
	}
}

func TestAIQueueSteerClearsQueue(t *testing.T) {
	a, pump, c := steerApp(t)
	requests := make(chan string, 8)
	canceled := make(chan struct{}, 1)
	release := make(chan struct{}, 1)
	defer func() {
		select {
		case release <- struct{}{}:
		default:
		}
	}()
	a.newModel = func(*conn) agent.Streamer {
		return steerModel(func(ctx context.Context, req llm.Request, emit func(llm.Event)) (llm.Message, error) {
			last := req.Messages[len(req.Messages)-1].Content
			requests <- last
			if last != "first turn" {
				return llm.Message{Content: "steered reply"}, nil
			}
			<-ctx.Done()
			canceled <- struct{}{}
			<-release
			return llm.Message{}, ctx.Err()
		})
	}

	c.ai.input = "first turn"
	a.sendAI(c)
	steerReceive(t, requests)
	c.ai.input = "q-one"
	a.sendAI(c)
	c.ai.input = "q-two"
	a.sendAI(c)
	if c.ai.queue.len() != 2 {
		t.Fatalf("queue len = %d, want 2", c.ai.queue.len())
	}

	c.ai.input = "second"
	toastsBefore := len(a.toasts)
	a.steerAI(c)
	s := c.ai
	if s.queue.len() != 0 {
		t.Fatalf("steer left %d queued messages", s.queue.len())
	}
	if len(a.toasts) != toastsBefore+1 {
		t.Fatalf("steer clear toast count = %d, want %d", len(a.toasts), toastsBefore+1)
	}
	m := locales.In("en")
	toast := a.toasts[len(a.toasts)-1](m)
	if toast.Title != m.AiQueueCleared() || toast.Type != "" {
		t.Fatalf("steer clear toast = %+v, want title %q without Type", toast, m.AiQueueCleared())
	}
	if s.steer == nil || s.steer.input != "second" || !s.interrupting || !s.running || s.input != "second" {
		t.Fatalf("steer flow disturbed: steer=%+v interrupting=%v running=%v input=%q", s.steer, s.interrupting, s.running, s.input)
	}

	steerReceive(t, canceled)
	release <- struct{}{}
	deadline := time.Now().Add(5 * time.Second)
	for s.turn < 2 || s.running {
		if time.Now().After(deadline) {
			t.Fatal("steered resend did not finish")
		}
		pump.next(t)
	}
	for {
		select {
		case fn := <-pump.work:
			fn()
		default:
			goto drained
		}
	}

drained:
	if s.steer != nil || s.running || s.queue.len() != 0 || !paneHas(a, c.id, "steered reply") {
		t.Fatalf("steered turn did not settle cleanly: steer=%+v running=%v queue=%d items=%+v", s.steer, s.running, s.queue.len(), s.items)
	}
}

func TestAIQueueLockedOrNoConsentKeepsQueueAndManualResume(t *testing.T) {
	a, pump, c := steerApp(t)
	requests := make(chan string, 16)
	release := make(chan error, 32)
	a.newModel = queueStreamModel(requests, release)
	defer settleAIQueue(t, c, pump, release)

	c.ai.input = "first"
	a.sendAI(c)
	steerReceive(t, requests)
	c.ai.input = "queued-1"
	a.sendAI(c)
	c.ai.input = "queued-2"
	a.sendAI(c)

	a.forgetConsent(c.host.ID)
	if a.consented(c.host.ID) {
		t.Fatal("consent was not revoked")
	}
	s := c.ai
	s.input = "draft during turn"
	release <- nil
	for s.running {
		pump.next(t)
	}
	if s.queue.len() != 2 || s.queue.items[0].input != "queued-1" {
		t.Fatalf("onAIDone without consent lost queue: %+v", s.queue.items)
	}
	if a.consent != nil {
		t.Fatalf("onAIDone auto-opened consent: %+v", a.consent)
	}
	if !a.aiQueueManualReady(c) {
		t.Fatal("manual resume should be ready while unlocked, idle and unpaused")
	}

	// Locked secret store blocks manual readiness and automatic pump.
	a.unlock.secretsReady.Store(false)
	if a.unlocked() {
		t.Fatal("secrets still reported unlocked")
	}
	if a.aiQueueManualReady(c) {
		t.Fatal("manual resume reported ready with locked secrets")
	}
	a.pumpAIQueue(c)
	if s.queue.len() != 2 || s.running || a.consent != nil {
		t.Fatal("pumpAIQueue moved queue while secrets locked")
	}
	a.unlock.secretsReady.Store(true)
	if !a.unlocked() || !a.aiQueueManualReady(c) {
		t.Fatal("manual resume did not recover after unlocking")
	}

	s.paused = true
	if a.aiQueueManualReady(c) {
		t.Fatal("manual resume reported ready while paused")
	}
	s.paused = false

	// Unconsented host: manual resume opens consent with resumeQueue.
	a.resumeAIQueueManual(c)
	if a.consent == nil || !a.consent.resumeQueue || !a.consent.open || a.consent.host != c.host.ID || a.consent.conn != c.id {
		t.Fatalf("manual resume consent = %+v", a.consent)
	}
	if s.queue.len() != 2 || s.running {
		t.Fatal("queue started before consent confirmed")
	}

	// Same branch as consentSheet's confirm button.
	ask := a.consent
	if err := a.grantConsent(ask.host); err != nil {
		t.Fatal(err)
	}
	id, resumeQueue := ask.conn, ask.resumeQueue
	ask.open = false
	a.consent = nil
	if resumeQueue {
		if cc := a.conns[id]; cc != nil {
			a.pumpAIQueue(cc)
		}
	}

	if a.consent != nil || !a.consented(c.host.ID) {
		t.Fatal("consent not granted and closed")
	}
	if !s.running || s.queue.len() != 1 || s.queue.items[0].input != "queued-2" {
		t.Fatalf("granted consent did not start queue head: running=%v queue=%+v", s.running, s.queue.items)
	}
	if s.input != "draft during turn" {
		t.Fatalf("queue resume overwrote draft: %q", s.input)
	}
	if req := steerReceive(t, requests); !strings.Contains(req, "queued-1") {
		t.Fatalf("started question = %q, want queued-1", req)
	}
}

func TestAIQueueStartFailureKeepsHead(t *testing.T) {
	a, _, c := steerApp(t)
	// Fresh pane has sess == nil; a nil Streamer from newModel makes ensureAI
	// fail with errAIProvider inside startAIQuestion before launch.
	a.newModel = func(*conn) agent.Streamer { return nil }
	s := c.ai
	dest := a.aiDestOf(c)
	if s.queue.add("stuck-head", nil, dest) != aiQueueOK || s.queue.add("stuck-second", nil, dest) != aiQueueOK {
		t.Fatal("enqueue failed")
	}
	s.input = "draft kept too"
	s.attach = []*aiAttach{{name: "keep.txt", data: []byte("k")}}
	headPtr := s.queue.items[0]
	genBefore, attachGenBefore, itemsBefore := s.gen, s.attachGen, len(s.items)

	a.pumpAIQueue(c)
	a.pumpAIQueue(c)

	if s.queue.len() != 2 || s.queue.items[0] != headPtr {
		t.Fatalf("failed start popped queue head: %+v", s.queue.items)
	}
	if s.running || s.turn != 0 {
		t.Fatalf("failed start launched a turn: running=%v turn=%d", s.running, s.turn)
	}
	if s.input != "draft kept too" || len(s.attach) != 1 || s.gen != genBefore || s.attachGen != attachGenBefore {
		t.Fatal("failed start mutated draft or generations")
	}
	if len(s.items) != itemsBefore+2 || s.items[len(s.items)-2].kind != "err" || s.items[len(s.items)-1].kind != "err" {
		t.Fatalf("ensureAI failure did not append err items on each try: %+v", s.items)
	}
	if a.consent != nil {
		t.Fatal("failed start opened consent dialog")
	}
}

func TestAIQueueStaleDestMismatchClearsWithToast(t *testing.T) {
	a, _, c := steerApp(t)
	started := make(chan string, 4)
	a.newModel = func(*conn) agent.Streamer {
		return steerModel(func(ctx context.Context, req llm.Request, emit func(llm.Event)) (llm.Message, error) {
			started <- "called"
			return llm.Message{Content: "ok"}, nil
		})
	}
	s := c.ai
	s.link = 0
	if s.queue.add("old-link-question", nil, a.aiDestOf(c)) != aiQueueOK {
		t.Fatal("first add failed")
	}
	// Simulate syncLink moving the pane to another terminal, then queue one
	// question that matches the new link.
	s.link = 4321
	if s.queue.add("new-link-question", nil, a.aiDestOf(c)) != aiQueueOK {
		t.Fatal("second add failed")
	}
	toastsBefore := len(a.toasts)

	a.pumpAIQueue(c)

	if s.queue.len() != 0 {
		t.Fatalf("destination mismatch did not clear whole queue: %+v", s.queue.items)
	}
	if s.running || s.turn != 0 || len(s.items) != 0 || len(started) != 0 {
		t.Fatalf("destination mismatch sent to new link: running=%v turn=%d items=%+v", s.running, s.turn, s.items)
	}
	if len(a.toasts) != toastsBefore+1 {
		t.Fatalf("toast count = %d, want %d", len(a.toasts), toastsBefore+1)
	}
	m := locales.In("en")
	toast := a.toasts[len(a.toasts)-1](m)
	if toast.Title != m.AiQueueCleared() || toast.Type != "" {
		t.Fatalf("mismatch toast = %+v", toast)
	}
}

func TestAIQueuePinFrozenAgainstShift(t *testing.T) {
	a, _, c := steerApp(t)
	m := locales.In("en")
	s := c.ai
	s.input, s.attach = "", nil
	s.gen, s.attachGen = 10, 5
	dest := a.aiDestOf(c)
	for _, in := range []struct {
		text  string
		files []*aiAttach
	}{{"A", nil}, {"B", []*aiAttach{{name: "b.txt", data: []byte("b")}}}, {"C", nil}} {
		if s.queue.add(in.text, in.files, dest) != aiQueueOK {
			t.Fatal("add failed")
		}
	}
	s.queuePin = s.queue.pin()
	if len(s.queuePin) != 3 {
		t.Fatalf("pinned %d rows, want 3", len(s.queuePin))
	}
	pre := a.aiQueueMenuEntries(m, c, s.queuePin)
	for i := 0; i < 3; i++ {
		if pre[i].Disabled || pre[i].Sub[0].Disabled || pre[i].Sub[1].Disabled {
			t.Fatalf("row %d unexpectedly disabled before shift", i)
		}
	}

	s.queue.popHead() // Queue is now [B, C]; pinned rows still point at [A, B, C].
	entries := a.aiQueueMenuEntries(m, c, s.queuePin)
	rem0, rem1 := s.queue.items[0], s.queue.items[1]
	for i := 0; i < 3; i++ {
		if !entries[i].Disabled || !entries[i].Sub[0].Disabled || !entries[i].Sub[1].Disabled {
			t.Fatalf("stale row %d reported enabled after shift: %+v", i, entries[i])
		}
		// Even a forced Do() must re-check and refuse.
		entries[i].Sub[0].Do()
		entries[i].Sub[1].Do()
	}
	if s.queue.len() != 2 || s.queue.items[0] != rem0 || s.queue.items[1] != rem1 ||
		s.queue.items[0].input != "B" || s.queue.items[1].input != "C" {
		t.Fatalf("stale Do() mutated shifted queue: %+v", s.queue.items)
	}
	if s.input != "" || s.attach != nil || s.gen != 10 || s.attachGen != 5 {
		t.Fatalf("stale edit Do() touched draft: input=%q gen=%d attachGen=%d", s.input, s.gen, s.attachGen)
	}

	// Live rows: a busy draft blocks edit (and Do too), not delete.
	s.input = "draft busy"
	live := a.aiQueueMenuEntries(m, c, s.queue.pin())
	if live[0].Disabled || !live[0].Sub[0].Disabled || live[0].Sub[1].Disabled {
		t.Fatalf("busy draft row availability wrong: %+v", live[0])
	}
	live[0].Sub[0].Do()
	if s.queue.len() != 2 || s.input != "draft busy" {
		t.Fatal("edit with busy draft still removed row")
	}
	live[0].Sub[1].Do()
	if s.queue.len() != 1 || s.queue.items[0].input != "C" || s.input != "draft busy" {
		t.Fatalf("delete row failed: queue=%+v input=%q", s.queue.items, s.input)
	}

	// Edit on an empty draft moves text and files into the composer.
	s.input = ""
	editable := a.aiQueueMenuEntries(m, c, s.queue.pin())
	if editable[0].Sub[0].Disabled {
		t.Fatal("edit disabled with empty draft")
	}
	editable[0].Sub[0].Do()
	if s.input != "C" || s.queue.len() != 0 || s.gen != 11 || s.attachGen != 6 {
		t.Fatalf("edit Do did not restore draft and remove row: input=%q len=%d gen=%d attachGen=%d", s.input, s.queue.len(), s.gen, s.attachGen)
	}
}

func TestAIQueueModelSwitchIgnoresStaleUsage(t *testing.T) {
	a, pump, c := steerApp(t)
	prov := settings.AIProvider{ID: "p1", Name: "P1", Format: settings.AIFormatChat, BaseURL: "https://example.invalid/v1",
		Model: "m1", Models: []string{"m1", "m2"}, ContextLimits: map[string]int{"m1": 10000, "m2": 20000}}
	st := a.Settings()
	st.AIProviders = []settings.AIProvider{prov}
	st.AIDefaultProvider = "p1"
	if err := a.ApplySettings(st); err != nil {
		t.Fatal(err)
	}
	c.ai.provider, c.ai.model = "p1", ""
	requests := make(chan string, 16)
	release := make(chan error, 32)
	a.newModel = queueStreamModel(requests, release)
	defer settleAIQueue(t, c, pump, release)

	c.ai.input = "turn one"
	a.sendAI(c)
	steerReceive(t, requests)
	s := c.ai
	p := a.paneProvider(c)
	if p == nil || paneModel(c, p) != "m1" {
		t.Fatalf("initial model = %v / %q", p, paneModel(c, p))
	}
	a.onAIEvent(c.id, agent.Event{Kind: agent.EventUsage, Usage: &llm.Usage{Total: 120}})
	if used, fromProvider := s.usage.tokens(s.items); used != 120 || !fromProvider {
		t.Fatalf("initial usage = (%d, %v)", used, fromProvider)
	}
	if s.queue.add("queued before switch", nil, a.aiDestOf(c)) != aiQueueOK {
		t.Fatal("enqueue failed")
	}

	a.chooseModel(c, p, "m2")
	if s.queue.len() != 0 {
		t.Fatal("model switch did not clear queue")
	}
	if !s.running {
		t.Fatal("same-provider model switch should not cancel the running turn")
	}
	if s.usage.limit(p, paneModel(c, p)) != 20000 {
		t.Fatal("limit did not follow switched model")
	}

	// Late usage from the old model's still-running turn must be ignored.
	a.onAIEvent(c.id, agent.Event{Kind: agent.EventUsage, Usage: &llm.Usage{Total: 98765}})
	if used, fromProvider := s.usage.tokens(s.items); fromProvider || used == 98765 {
		t.Fatalf("stale usage recorded after model switch: (%d, %v)", used, fromProvider)
	}

	release <- nil
	for s.running {
		pump.next(t)
	}

	// Next turn's launch calls beginTurn, lifting ignore for the new model.
	c.ai.input = "turn two"
	a.sendAI(c)
	if s.usage.ignore || s.usage.reported {
		t.Fatal("beginTurn did not reset usage tracker for new model")
	}
	a.onAIEvent(c.id, agent.Event{Kind: agent.EventUsage, Usage: &llm.Usage{Total: 777}})
	if used, fromProvider := s.usage.tokens(s.items); used != 777 || !fromProvider {
		t.Fatalf("new model usage not recorded: (%d, %v)", used, fromProvider)
	}
}

func TestAIContextResetOnResetChatNotOnFirstConv(t *testing.T) {
	a, pump, c := steerApp(t)
	requests := make(chan string, 16)
	release := make(chan error, 32)
	a.newModel = queueStreamModel(requests, release)
	defer settleAIQueue(t, c, pump, release)

	s := c.ai
	s.conv, s.title, s.created = history.NewID(), "existing", time.Now()
	s.items = []aiItem{{kind: "user", text: "previous question text"}, {kind: "text", text: "previous answer text"}}
	s.usage.record(4321)
	if !s.usage.reported {
		t.Fatal("usage.record did not mark reported")
	}
	if s.queue.add("queued before new chat", nil, a.aiDestOf(c)) != aiQueueOK {
		t.Fatal("enqueue failed")
	}

	a.NewChat(c.id)
	if s.queue.len() != 0 {
		t.Fatalf("NewChat left %d queued messages", s.queue.len())
	}
	if s.usage.reported || s.usage.lastTotal != 0 || s.usage.ignore {
		t.Fatalf("resetChat did not reset usage: %+v", s.usage)
	}
	if used, fromProvider := s.usage.tokens(s.items); fromProvider || used != 0 {
		t.Fatalf("tokens after NewChat = (%d, %v)", used, fromProvider)
	}
	if s.conv != "" {
		t.Fatal("resetChat did not clear conv")
	}

	// noteQuestion on the first question must not wipe queue or usage.
	if s.queue.add("still queued at first question", nil, a.aiDestOf(c)) != aiQueueOK {
		t.Fatal("enqueue failed")
	}
	s.usage.record(888)
	a.noteQuestion(c, "first question of new conv", nil)
	if s.conv == "" {
		t.Fatal("noteQuestion did not assign conv on first question")
	}
	if s.queue.len() != 1 || !s.usage.reported || s.usage.lastTotal != 888 {
		t.Fatalf("noteQuestion cleared queue or usage: len=%d usage=%+v", s.queue.len(), s.usage)
	}

	// End-to-end first SendAI into an empty conversation likewise keeps queue.
	s.conv, s.title = "", ""
	a.SendAI(c.id, "real first question")
	if s.conv == "" {
		t.Fatal("first SendAI did not allocate conv")
	}
	if s.queue.len() != 1 || s.queue.items[0].input != "still queued at first question" {
		t.Fatalf("first SendAI cleared or consumed queue while starting: %+v", s.queue.items)
	}
}

func TestAIContextUsageIgnoresInterruptedOrDroppedEstimate(t *testing.T) {
	a, _, c := steerApp(t)
	s := c.ai

	// 1. Dropping an err item behind an already-advanced cursor.
	s.conv, s.running, s.turnStart = "", false, 0
	s.items = []aiItem{
		{kind: "user", text: "question zero text body"},
		{kind: "text", text: "answer one text body!!"},
		{kind: "err", text: "error to drop"},
		{kind: "text", text: "answer three body text after error"},
		{kind: "text", text: "answer four final words here"},
	}
	s.usage.reset()
	s.usage.tokens(s.items[:3]) // Cursor lands inside items[2], before trailing text.
	noResetDrop := s.usage

	a.dropAIItem(c, 2)

	gotDrop, fromProvider := s.usage.tokens(s.items)
	var freshDrop aiContextTracker
	wantDrop, _ := freshDrop.tokens(s.items)
	if fromProvider || gotDrop != wantDrop {
		t.Fatalf("estimate after dropAIItem = (%d, %v), want (%d, false)", gotDrop, fromProvider, wantDrop)
	}
	if stale, _ := noResetDrop.tokens(s.items); stale == wantDrop {
		t.Fatalf("test not sensitive to dropAIItem resetEstimate: un-reset cursor also gave %d", stale)
	}

	// 2. Interruption replacing turn items via onAIDone (no runner alive).
	s.usage.reset()
	s.turnStart, s.turn, s.running, s.interrupting, s.steer, s.cancel, s.sess, s.paused = 0, 1, true, true, nil, nil, nil, false
	s.items = []aiItem{
		{kind: "user", text: strings.Repeat("a", 20)},
		{kind: "think", text: "thinkthinkthinkt"}, // discarded by finishInterruption, not counted by tokens
		{kind: "user", text: strings.Repeat("c", 20)},
		{kind: "user", text: strings.Repeat("d", 20)},
		{kind: "user", text: strings.Repeat("e", 20)},
	}
	s.usage.tokens(s.items[:2]) // Cursor at index 1, offset 16, quarters 20.
	noResetInterrupt := s.usage

	a.onAIDone(c.id, context.Canceled)

	if s.running || s.interrupting {
		t.Fatal("onAIDone did not finish interruption")
	}
	gotInt, fromProviderInt := s.usage.tokens(s.items)
	var freshInt aiContextTracker
	wantInt, _ := freshInt.tokens(s.items)
	if fromProviderInt || gotInt != wantInt {
		t.Fatalf("estimate after interruption = (%d, %v), want (%d, false)", gotInt, fromProviderInt, wantInt)
	}
	if stale, _ := noResetInterrupt.tokens(s.items); stale == wantInt {
		t.Fatalf("test not sensitive to interruption resetEstimate: un-reset cursor also gave %d", stale)
	}
}
