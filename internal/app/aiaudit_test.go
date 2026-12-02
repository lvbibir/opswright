package app

import (
	"testing"

	"github.com/lvbibir/opswright/internal/ai/agent"
	"github.com/lvbibir/opswright/locales"
)

// An audit failure lands on the pane's timeline as an error line, with
// the reason kept.
func TestAuditNoticeReachesTheTimeline(t *testing.T) {
	a, _ := newTestApp(t)
	h := savedHost(t, a, "web", "10.0.0.8")
	id, err := a.OpenAI(h.ID, openAt{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := a.conns[id]
	a.onAIEvent(id, agent.Event{Kind: agent.EventNotice, Text: "audit-failed:no space left on device"})
	n := len(c.ai.items)
	if n < 1 || c.ai.items[n-1].kind != "err" || c.ai.items[n-1].text != "audit-failed:no space left on device" {
		t.Fatalf("items %+v", c.ai.items)
	}
	if c.ai.paused || c.ai.running {
		t.Fatalf("paused %v running %v", c.ai.paused, c.ai.running)
	}
	m := locales.In("en")
	if aiErrLine(m, "audit-failed:no space left on device") != m.AiAuditRecordFailed("no space left on device") {
		t.Fatal("audit code not mapped to its message")
	}
}
