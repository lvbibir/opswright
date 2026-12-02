package app

import (
	"testing"

	"github.com/lvbibir/opswright/internal/ai/agent"
)

// TestItemMessages checks the built-in agent's messages rebuilt from what
// a pane showed: alternating questions and answers, the latest that fit.
func TestItemMessages(t *testing.T) {
	items := []aiItem{
		{kind: "text", text: "a reply without a question"},
		{kind: "user", text: "one"},
		{kind: "text", text: "1"},
		{kind: "user", text: "two"},
		{kind: "err", text: "timeout"},
		{kind: "user", text: "three"},
		{kind: "tool", tool: agent.ToolCard{Name: "run_command", Command: "ls\n  -la"}},
	}
	got := itemMessages(items, replayMax)
	want := []string{"user:one", "assistant:1", "user:two", "assistant:(no reply)", "user:three", "assistant:[Tool: run_command ls -la]"}
	if len(got) != len(want) {
		t.Fatalf("messages %+v", got)
	}
	for i, m := range got {
		if m.Role+":"+m.Content != want[i] {
			t.Fatalf("message %d = %s:%s, want %s", i, m.Role, m.Content, want[i])
		}
	}
	if got := itemMessages(items, 10); len(got) != 2 || got[0].Content != "three" {
		t.Fatalf("capped messages %+v", got)
	}
	if got := itemMessages(nil, replayMax); got != nil {
		t.Fatalf("no conversation rebuilt %+v", got)
	}
}
