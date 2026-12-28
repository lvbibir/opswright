package app

import (
	"reflect"
	"testing"

	"github.com/lvbibir/opswright/internal/settings"
)

func TestProviderFormContextLimitWriteAndTypeSafe(t *testing.T) {
	f := &providerForm{model: "gpt-x", ctxModel: "gpt-x", useCtxLimit: true, ctxLimit: 131072}
	p := f.provider("p1")
	if !reflect.DeepEqual(p.ContextLimits, map[string]int{"gpt-x": 131072}) || p.MaxTokens != nil {
		t.Fatalf("provider = ContextLimits %v, MaxTokens %v", p.ContextLimits, p.MaxTokens)
	}

	f.useTokens, f.tokens = true, 2048
	p = f.provider("p1")
	if p.MaxTokens == nil || *p.MaxTokens != 2048 || p.ContextLimits["gpt-x"] != 131072 {
		t.Fatalf("ContextLimits changed MaxTokens: MaxTokens %v, ContextLimits %v", p.MaxTokens, p.ContextLimits)
	}
	f.useTokens = false

	f.useCtxLimit = false
	f.commitContextLimit()
	if f.ctxLimits != nil || f.provider("p1").ContextLimits != nil {
		t.Fatalf("unchecked limit kept entries: %#v", f.ctxLimits)
	}

	f.useCtxLimit = true
	for _, v := range []float64{0, -4096, float64(settings.AIContextLimitMax) + 1} {
		f.ctxLimit = v
		f.commitContextLimit()
		if f.ctxLimits != nil || f.provider("p1").ContextLimits != nil {
			t.Fatalf("invalid limit %v written: %#v", v, f.ctxLimits)
		}
	}

	f.ctxModel = ""
	f.ctxLimit, f.useCtxLimit = 32768, true
	f.ctxLimits = map[string]int{"keep": 8192}
	f.commitContextLimit()
	if !reflect.DeepEqual(f.ctxLimits, map[string]int{"keep": 8192}) {
		t.Fatalf("empty ctxModel wrote or deleted entries: %#v", f.ctxLimits)
	}

	ts := &providerForm{model: "gpt-x", ctxModel: "gpt-x", format: formatIndex(settings.AIFormatTypeSafe),
		useCtxLimit: true, ctxLimit: 131072}
	ts.commitContextLimit()
	if ts.ctxLimits != nil || ts.provider("p1").ContextLimits != nil {
		t.Fatalf("TypeSafe format wrote context limit: %#v", ts.ctxLimits)
	}
}

func TestProviderFormContextLimitModelSwitchKeepsAll(t *testing.T) {
	f := &providerForm{model: "A", ctxModel: "A", useCtxLimit: true, ctxLimit: 32768,
		ctxLimits: map[string]int{"A": 32768, "B": 16384}}

	f.model = "B"
	f.syncContextLimitModel()
	if f.ctxModel != "B" || !f.useCtxLimit || f.ctxLimit != 16384 {
		t.Fatalf("controls after switch = model %q on %v limit %v", f.ctxModel, f.useCtxLimit, f.ctxLimit)
	}
	if p := f.provider("p1"); !reflect.DeepEqual(p.ContextLimits, map[string]int{"A": 32768, "B": 16384}) {
		t.Fatalf("after switch A->B ContextLimits = %v", p.ContextLimits)
	}

	f.useCtxLimit = false
	if p := f.provider("p1"); !reflect.DeepEqual(p.ContextLimits, map[string]int{"A": 32768}) {
		t.Fatalf("after unchecking B ContextLimits = %v", p.ContextLimits)
	}

	f.model = "C"
	f.syncContextLimitModel()
	if f.ctxModel != "C" || f.useCtxLimit || f.ctxLimit != 32768 {
		t.Fatalf("controls for unconfigured C = model %q on %v limit %v", f.ctxModel, f.useCtxLimit, f.ctxLimit)
	}
	f.useCtxLimit = true
	p := f.provider("p1")
	if !reflect.DeepEqual(p.ContextLimits, map[string]int{"A": 32768, "C": 32768}) || !settings.ValidContextLimit(p.ContextLimits["C"]) {
		t.Fatalf("default 32768 not saved for C: %v", p.ContextLimits)
	}
}

func TestProviderFormContextLimitCloneAndDefaults(t *testing.T) {
	orig := settings.AIProvider{ID: "p1", Name: "P", Format: settings.AIFormatChat,
		BaseURL: "https://example.test/v1", Model: "m1",
		ContextLimits: map[string]int{"m1": 65536, "m2": 8192}}
	a := &App{}
	a.openProvider(&orig)
	f := a.prov
	if f == nil || f.ctxModel != "m1" || !f.useCtxLimit || f.ctxLimit != 65536 {
		t.Fatalf("loaded form = %+v", f)
	}
	if !f.advanced {
		t.Fatal("provider with only ContextLimits did not open advanced section")
	}
	if !reflect.DeepEqual(f.ctxLimits, orig.ContextLimits) {
		t.Fatalf("loaded ctxLimits = %v", f.ctxLimits)
	}

	f.ctxLimits["m3"] = 4096
	f.ctxLimit = 70000
	got := f.provider("p1")
	if got.ContextLimits["m1"] != 70000 || got.ContextLimits["m3"] != 4096 {
		t.Fatalf("saved ContextLimits = %v", got.ContextLimits)
	}
	wantOrig := map[string]int{"m1": 65536, "m2": 8192}
	if !reflect.DeepEqual(orig.ContextLimits, wantOrig) {
		t.Fatalf("form edit mutated original provider map: %v", orig.ContextLimits)
	}

	got.ContextLimits["m1"] = 1024
	got.ContextLimits["m4"] = 2048
	delete(got.ContextLimits, "m3")
	if f.ctxLimits["m1"] != 70000 || f.ctxLimits["m3"] != 4096 {
		t.Fatalf("mutating returned map changed form ctxLimits: %v", f.ctxLimits)
	}
	if _, ok := f.ctxLimits["m4"]; ok {
		t.Fatalf("mutating returned map added key to form ctxLimits: %v", f.ctxLimits)
	}

	a.openProvider(&settings.AIProvider{ID: "p2", Model: "m-none", ContextLimits: map[string]int{"other": 8192}})
	if f2 := a.prov; f2.useCtxLimit || f2.ctxLimit != 32768 || !reflect.DeepEqual(f2.ctxLimits, map[string]int{"other": 8192}) {
		t.Fatalf("other-model limits not preserved on load: ctxLimit=%v on=%v ctxLimits=%v", f2.ctxLimit, f2.useCtxLimit, f2.ctxLimits)
	}

	a.openProvider(nil)
	if fn := a.prov; fn.ctxLimit != 32768 || fn.useCtxLimit || fn.ctxModel != "" || fn.ctxLimits != nil || fn.advanced {
		t.Fatalf("new form defaults = ctxLimit %v useCtxLimit %v ctxModel %q ctxLimits %v advanced %v",
			fn.ctxLimit, fn.useCtxLimit, fn.ctxModel, fn.ctxLimits, fn.advanced)
	}
}

func TestApplySettingsContextLimitDoesNotInterruptTurn(t *testing.T) {
	a := &App{}
	a.unlock.ready.Store(true)
	a.p.DataDir = ""

	base := settings.Default()
	base.AIProviders = []settings.AIProvider{{
		ID: "p1", Name: "P", Format: settings.AIFormatChat,
		BaseURL: "https://example.test/v1", Model: "gpt-x",
	}}
	base.Normalize()
	a.settings = base

	cancelCalled := false
	c := &conn{id: 1, ai: &aiState{provider: "p1", running: true, cancel: func() { cancelCalled = true }}}
	a.conns = map[int]*conn{1: c}

	next := base
	next.AIProviders = append([]settings.AIProvider(nil), base.AIProviders...)
	next.AIProviders[0].ContextLimits = map[string]int{"gpt-x": 65536}
	if err := a.ApplySettings(next); err != nil {
		t.Fatalf("ApplySettings with ContextLimits change: %v", err)
	}
	if cancelCalled {
		t.Fatal("ContextLimits-only change cancelled the running turn")
	}
	if got := a.Settings().AIProviders[0].ContextLimits["gpt-x"]; got != 65536 {
		t.Fatalf("ContextLimits not applied to settings: got %d", got)
	}

	next2 := a.Settings()
	next2.AIProviders = append([]settings.AIProvider(nil), next.AIProviders...)
	next2.AIProviders[0].BaseURL = "https://example.test/v2"
	if err := a.ApplySettings(next2); err != nil {
		t.Fatalf("ApplySettings with BaseURL change: %v", err)
	}
	if !cancelCalled {
		t.Fatal("BaseURL change did not cancel the running turn")
	}

	revA := settings.AIProvider{ID: "rev", BaseURL: "https://example.test/v1", Model: "m",
		ContextLimits: map[string]int{"m": 32768}}
	revB := revA
	revB.ContextLimits = map[string]int{"m": 131072, "other": 8192}
	if !providerTurnEqual(&revA, &revB) {
		t.Fatal("providerTurnEqual false for review provider differing only in ContextLimits")
	}
	revC := revB
	revC.MaxTokens = new(int)
	*revC.MaxTokens = 4096
	if providerTurnEqual(&revA, &revC) {
		t.Fatal("providerTurnEqual true when MaxTokens changed")
	}
}
