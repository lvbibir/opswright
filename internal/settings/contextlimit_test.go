package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestValidContextLimitBounds(t *testing.T) {
	if AIContextLimitMin != 1024 || AIContextLimitMax != 10_000_000 {
		t.Fatalf("bounds = %d..%d", AIContextLimitMin, AIContextLimitMax)
	}
	for _, n := range []int{-1, 0, 1, 1023, 10_000_001} {
		if ValidContextLimit(n) {
			t.Errorf("ValidContextLimit(%d) = true, want false", n)
		}
	}
	for _, n := range []int{1024, 4096, 128_000, 10_000_000} {
		if !ValidContextLimit(n) {
			t.Errorf("ValidContextLimit(%d) = false, want true", n)
		}
	}
}

func TestAIProviderContextLimitsNormalize(t *testing.T) {
	p := AIProvider{
		ID:        " p ",
		Format:    AIFormatChat,
		MaxTokens: ptr(4096),
		ContextLimits: map[string]int{
			"min":   1024,
			"max":   10_000_000,
			"ok":    64_000,
			"zero":  0,
			"neg":   -10,
			"small": 1023,
			"huge":  10_000_001,
		},
	}
	p.normalize()
	want := map[string]int{"min": 1024, "max": 10_000_000, "ok": 64_000}
	if !reflect.DeepEqual(p.ContextLimits, want) {
		t.Fatalf("ContextLimits after normalize = %#v, want %#v", p.ContextLimits, want)
	}
	if p.MaxTokens == nil || *p.MaxTokens != 4096 {
		t.Fatalf("normalize changed MaxTokens: %+v", p.MaxTokens)
	}

	for _, in := range []map[string]int{
		nil,
		{},
		{"zero": 0, "neg": -1, "small": 100, "huge": 20_000_000},
	} {
		p := AIProvider{ContextLimits: in}
		p.normalize()
		if p.ContextLimits != nil {
			t.Errorf("ContextLimits(%#v) normalized to non-nil %#v", in, p.ContextLimits)
		}
	}

	s := Default()
	s.AIProviders = []AIProvider{{
		ID: "p1", Format: AIFormatChat, MaxTokens: ptr(512),
		ContextLimits: map[string]int{"keep": 8192, "drop": 0},
	}}
	s.Normalize()
	if got := s.AIProviders[0].ContextLimits; !reflect.DeepEqual(got, map[string]int{"keep": 8192}) {
		t.Fatalf("Settings.Normalize did not clean ContextLimits: %#v", got)
	}
	if s.AIProviders[0].MaxTokens == nil || *s.AIProviders[0].MaxTokens != 512 {
		t.Fatal("Settings.Normalize coupled MaxTokens to ContextLimits")
	}
}

func TestAIProviderContextLimitsRoundTrip(t *testing.T) {
	in := AIProvider{
		ID: "p1", Name: "lab", BaseURL: "https://models.example.test/v1", Model: "m1",
		Format: AIFormatChat, MaxTokens: ptr(1234),
		ContextLimits: map[string]int{"m1": 128_000, "m2": 32_768},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"contextLimits"`) {
		t.Fatalf("JSON missing contextLimits key: %s", b)
	}
	var decoded AIProvider
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.ContextLimits, in.ContextLimits) || decoded.MaxTokens == nil || *decoded.MaxTokens != 1234 {
		t.Fatalf("JSON round trip = %+v", decoded)
	}

	emptyJSON, err := json.Marshal(AIProvider{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyJSON), "contextLimits") {
		t.Fatalf("nil ContextLimits not omitted: %s", emptyJSON)
	}

	path := filepath.Join(t.TempDir(), "settings.json")
	s := Default()
	s.AIProviders = []AIProvider{in}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.AIProviders) != 1 || !reflect.DeepEqual(loaded.AIProviders[0].ContextLimits, in.ContextLimits) {
		t.Fatalf("Save/Load ContextLimits = %+v", loaded.AIProviders)
	}
	if lp := loaded.AIProviders[0]; lp.MaxTokens == nil || *lp.MaxTokens != 1234 {
		t.Fatalf("Save/Load changed MaxTokens: %+v", lp.MaxTokens)
	}

	// Load runs Normalize, removing invalid entries written to disk while
	// leaving valid entries and MaxTokens untouched.
	dirty := Default()
	dirty.AIProviders = []AIProvider{{
		ID: "p1", Format: AIFormatChat, MaxTokens: ptr(2048),
		ContextLimits: map[string]int{"good": 4096, "zero": 0, "neg": -3, "big": 99_000_000},
	}}
	if err := Save(path, dirty); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.AIProviders[0].ContextLimits; !reflect.DeepEqual(got, map[string]int{"good": 4096}) {
		t.Fatalf("Load normalized ContextLimits = %#v", got)
	}
	if lp := loaded.AIProviders[0]; lp.MaxTokens == nil || *lp.MaxTokens != 2048 {
		t.Fatal("Load normalization altered MaxTokens")
	}

	raw := `{"aiProviders":[{"id":"p2","baseUrl":"https://example.test/v1","model":"m","contextLimits":{"bad":0}}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AIProviders[0].ContextLimits != nil {
		t.Fatalf("all-invalid ContextLimits after Load = %#v, want nil", loaded.AIProviders[0].ContextLimits)
	}
}
