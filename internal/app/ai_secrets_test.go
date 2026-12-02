package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lvbibir/opswright/internal/ai/history"
	"github.com/lvbibir/opswright/internal/keychain"
	"github.com/lvbibir/opswright/internal/settings"
	"github.com/lvbibir/opswright/locales"
)

// TestAIHistorySaveFailureKeepsCurrentConversation: a history that cannot
// be written leaves the open conversation alone and says so.
func TestAIHistorySaveFailureKeepsCurrentConversation(t *testing.T) {
	a, tt := newTestApp(t)
	h := savedHost(t, a, "AI host", "host.example")
	id, err := a.OpenAI(h.ID, openAt{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := a.conns[id]
	a.noteQuestion(c, "unsaved conversation", nil)
	c.ai.items = []aiItem{{kind: "user", text: "unsaved conversation"}}
	conv := c.ai.conv
	if err := os.WriteFile(filepath.Join(a.p.DataDir, "ai-history"), []byte("block directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.NewChat(id)
	tt.Frame()
	if c.ai.conv != conv || len(c.ai.items) != 1 || !tt.HasText(locales.In("en").AiHistorySaveFailed()) {
		t.Fatal("save failure dropped current conversation or hid error")
	}
}

// TestAIProviderClientPreservesLockedFailure: a locked store reports
// locked, never a missing key.
func TestAIProviderClientPreservesLockedFailure(t *testing.T) {
	a, _ := newTestApp(t)
	p := &settings.AIProvider{ID: "test", BaseURL: "https://example.com", Model: "test"}
	// A store with no entry reports it missing.
	if _, err := a.providerClient(p); !errors.Is(err, errAIKey) {
		t.Fatalf("missing key: %v", err)
	}
	if err := a.kc.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.providerClient(p); !errors.Is(err, keychain.ErrLocked) || errors.Is(err, errAIKey) {
		t.Fatalf("locked key reported missing: %v", err)
	}
}

// TestAIHistoryReadOrDeleteFailurePreservesConversation: damaged history
// is reported, never presented as empty, and the open conversation stays.
func TestAIHistoryReadOrDeleteFailurePreservesConversation(t *testing.T) {
	a, tt := newTestApp(t)
	h := savedHost(t, a, "AI host", "host.example")
	prior := history.Conversation{ID: history.NewID(), Host: h.ID, Title: "previous", Created: time.Now(), Updated: time.Now(), Items: []history.Item{{Kind: "text", Text: "previous answer"}}}
	if err := a.chatHistory().Save(prior); err != nil {
		t.Fatal(err)
	}
	id, err := a.OpenAI(h.ID, openAt{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := a.conns[id]
	a.noteQuestion(c, "unsaved current", nil)
	c.ai.items = []aiItem{{kind: "user", text: "unsaved current"}}
	current := c.ai.conv
	indices, err := filepath.Glob(filepath.Join(a.p.DataDir, "ai-history", "*", "index"))
	if err != nil || len(indices) != 1 {
		t.Fatalf("history index: %v %v", indices, err)
	}
	if err := os.WriteFile(indices[0], []byte("damaged ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Loading the prior file succeeds, but saving the current index fails.
	a.OpenChat(id, prior.ID)
	if c.ai.conv != current || len(c.ai.items) != 1 {
		t.Fatal("open discarded unsaved conversation after save failure")
	}
	a.ClearChat(id)
	if c.ai.conv != current || len(c.ai.items) != 1 {
		t.Fatal("clear discarded conversation after delete failure")
	}
	a.DeleteChat(h.ID, current)
	if c.ai.conv != current || len(c.ai.items) != 1 {
		t.Fatal("delete discarded conversation after delete failure")
	}
	tt.Frame()
	mustClick(t, tt, locales.In("en").AiChatHistory())
	tt.Frame()
	if !tt.HasText(locales.In("en").AiHistoryLoadFailed()) || tt.HasText(locales.In("en").AiHistoryEmpty()) {
		t.Fatal("damaged history was presented as empty")
	}
}
