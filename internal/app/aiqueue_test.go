package app

import (
	"bytes"
	"slices"
	"testing"

	"github.com/lvbibir/opswright/internal/settings"
)

func TestAIQueueAddLimitsAndCopy(t *testing.T) {
	dest := aiDestination{hostID: "h1", provider: "p1", model: "m1", effort: "high", link: 1, inTerm: true}
	var q aiQueue
	if err := q.add(" \t\n  ", nil, dest); err != aiQueueEmpty || q.len() != 0 {
		t.Fatalf("blank draft: err=%v len=%d", err, q.len())
	}

	raw := []byte("payload")
	orig := &aiAttach{name: "note.txt", data: raw}
	text := "  保留空白\n second line  "
	if err := q.add(text, []*aiAttach{orig}, dest); err != aiQueueOK {
		t.Fatalf("add failed: %v", err)
	}
	if err := q.add("   ", []*aiAttach{{name: "b.txt", data: []byte("b")}}, dest); err != aiQueueOK {
		t.Fatalf("whitespace input with attachment rejected: %v", err)
	}
	raw[0] = 'X'
	orig.name = "renamed.txt"
	orig.data = []byte("replaced")
	got := q.items[0]
	if got.input != text || got.files[0].name != "note.txt" || string(got.files[0].data) != "payload" {
		t.Fatalf("queued item not isolated copy: %+v", got)
	}
	if got.files[0] == orig {
		t.Fatal("queued attachment pointer was not cloned")
	}
	pinned := q.pin()
	pinned[0] = nil
	if q.items[0] != got {
		t.Fatal("pin did not return an independent slice")
	}

	q = aiQueue{}
	for i := 0; i < maxAIQueue; i++ {
		if err := q.add("question", nil, dest); err != aiQueueOK {
			t.Fatalf("add %d failed: %v", i, err)
		}
	}
	beforeLen, beforeBytes := q.len(), q.itemsBytes()
	if err := q.add("one too many", nil, dest); err != aiQueueFull {
		t.Fatalf("17th add err=%v, want aiQueueFull", err)
	}
	if q.len() != beforeLen || q.itemsBytes() != beforeBytes {
		t.Fatalf("failed full add mutated queue: len=%d bytes=%d", q.len(), q.itemsBytes())
	}

	q = aiQueue{}
	first := bytes.Repeat([]byte("a"), maxAttachTotal-4)
	if err := q.add("large", []*aiAttach{{data: first}}, dest); err != aiQueueOK {
		t.Fatalf("large add failed: %v", err)
	}
	if err := q.add("exact", []*aiAttach{{data: make([]byte, 4)}}, dest); err != aiQueueOK {
		t.Fatalf("exact maxAttachTotal rejected: %v", err)
	}
	if q.itemsBytes() != maxAttachTotal {
		t.Fatalf("itemsBytes=%d, want %d", q.itemsBytes(), maxAttachTotal)
	}
	beforeLen, beforeBytes = q.len(), q.itemsBytes()
	if err := q.add("over", []*aiAttach{{data: make([]byte, 1)}}, dest); err != aiQueueBytes {
		t.Fatalf("over limit err=%v, want aiQueueBytes", err)
	}
	if q.len() != beforeLen || q.itemsBytes() != beforeBytes {
		t.Fatalf("over-limit add mutated queue: len=%d bytes=%d", q.len(), q.itemsBytes())
	}

	q.items = append(q.items, &aiQueued{files: []*aiAttach{nil, {data: []byte("xy")}}}, nil)
	if q.itemsBytes() != maxAttachTotal+2 {
		t.Fatalf("nil file handling itemsBytes=%d", q.itemsBytes())
	}

	a := &App{settings: settings.Settings{AIProviders: []settings.AIProvider{
		{ID: "p1", Model: "provider-model", Format: settings.AIFormatChat},
	}}}
	c := &conn{ai: &aiState{provider: "p1", effort: "high", link: 2, inTerm: true, conv: "conv-1"}}
	c.host.ID = "host-1"
	wantDest := aiDestination{hostID: "host-1", provider: "p1", model: "provider-model", effort: "high", link: 2, inTerm: true}
	if d := a.aiDestOf(c); d != wantDest {
		t.Fatalf("aiDestOf default model = %+v, want %+v", d, wantDest)
	}
	c.ai.conv = "conv-2"
	if d := a.aiDestOf(c); d != wantDest {
		t.Fatalf("conversation ID changed destination: %+v", d)
	}
	c.ai.model = "chosen-model"
	if d := a.aiDestOf(c); d.model != "chosen-model" {
		t.Fatalf("aiDestOf explicit model = %q", d.model)
	}
	c.ai.provider = "deleted-provider"
	c.ai.model = "raw-model"
	if d := a.aiDestOf(c); d.model != "raw-model" || d.provider != "deleted-provider" {
		t.Fatalf("aiDestOf nil provider fallback = %+v", d)
	}
}

func TestAIQueuePointerRowSafety(t *testing.T) {
	dest := aiDestination{hostID: "h1", provider: "p1", model: "m1", effort: "high", link: 1}
	var q aiQueue
	for _, s := range []string{"A", "B", "C"} {
		if err := q.add(s, nil, dest); err != aiQueueOK {
			t.Fatal(err)
		}
	}
	rows := q.pin()
	if !q.rowAvailable(rows, 0, dest, false) {
		t.Fatal("row 0 should be available")
	}
	if q.rowAvailable(rows, -1, dest, false) || q.rowAvailable(rows, len(rows), dest, false) || q.rowAvailable(rows, 0, dest, true) {
		t.Fatal("out-of-range or extraBlocked row reported available")
	}
	if _, _, changed, err := q.removeRow(rows, 0, false, dest, true, true); changed || err != aiQueueStale || q.len() != 3 {
		t.Fatalf("extraBlocked remove: changed=%v err=%v len=%d", changed, err, q.len())
	}

	q.popHead()
	if q.len() != 2 {
		t.Fatalf("popHead len=%d", q.len())
	}
	for i := range rows {
		if q.rowAvailable(rows, i, dest, false) {
			t.Fatalf("stale row %d available after head popped", i)
		}
		if _, _, changed, err := q.removeRow(rows, i, false, dest, true, false); changed || err != aiQueueStale {
			t.Fatalf("stale row %d remove: changed=%v err=%v", i, changed, err)
		}
	}
	if q.len() != 2 || q.items[0].input != "B" || q.items[1].input != "C" {
		t.Fatalf("stale removal touched shifted queue: %+v", q.items)
	}

	fresh := q.pin()
	for _, bad := range []aiDestination{
		{hostID: "h2", provider: dest.provider, model: dest.model, effort: dest.effort, link: dest.link},
		{hostID: dest.hostID, provider: "p2", model: dest.model, effort: dest.effort, link: dest.link},
		{hostID: dest.hostID, provider: dest.provider, model: "m2", effort: dest.effort, link: dest.link},
		{hostID: dest.hostID, provider: dest.provider, model: dest.model, effort: "low", link: dest.link},
		{hostID: dest.hostID, provider: dest.provider, model: dest.model, effort: dest.effort, link: 9},
		{hostID: dest.hostID, provider: dest.provider, model: dest.model, effort: dest.effort, link: dest.link, inTerm: true},
	} {
		if q.rowAvailable(fresh, 0, bad, false) {
			t.Fatalf("row available under changed destination %+v", bad)
		}
		if _, _, changed, err := q.removeRow(fresh, 0, false, bad, true, false); changed || err != aiQueueStale {
			t.Fatalf("changed destination remove: changed=%v err=%v", changed, err)
		}
	}
	if q.len() != 2 {
		t.Fatalf("destination mismatch mutated queue: %d", q.len())
	}

	removedPtr := q.items[1]
	text, files, changed, err := q.removeRow(fresh, 1, false, dest, true, false)
	if !changed || err != aiQueueOK || text != "" || files != nil {
		t.Fatalf("valid delete = (%q, %v, %v, %v)", text, files, changed, err)
	}
	if q.len() != 1 || q.items[0].input != "B" || slices.Contains(q.items, removedPtr) {
		t.Fatalf("valid delete left wrong items: %+v", q.items)
	}
}

func TestAIQueueRemoveRowEdit(t *testing.T) {
	dest := aiDestination{hostID: "h1", model: "m1"}
	f0 := &aiAttach{name: "one.txt", data: []byte("1")}
	f1 := &aiAttach{name: "two.txt", data: []byte("22")}
	var q aiQueue
	for _, it := range []*aiQueued{
		{input: "first", files: []*aiAttach{f0}, dest: dest},
		{input: "  second\nline  ", files: []*aiAttach{f1}, dest: dest},
		{input: "third", dest: dest},
	} {
		cp := *it
		q.items = append(q.items, &cp)
	}
	rows := q.pin()

	text, files, changed, err := q.removeRow(rows, 1, true, dest, false, false)
	if changed || err != aiQueueDraftBusy || text != "" || files != nil {
		t.Fatalf("busy draft edit = (%q, %v, %v, %v)", text, files, changed, err)
	}
	if q.len() != 3 || q.items[1].input != "  second\nline  " || q.items[1].files[0] != f1 {
		t.Fatal("rejected edit mutated queue")
	}
	if _, _, changed, err := q.removeRow(rows, 1, true, dest, true, true); changed || err != aiQueueStale || q.len() != 3 {
		t.Fatalf("extraBlocked edit = changed=%v err=%v", changed, err)
	}

	text, files, changed, err = q.removeRow(rows, 1, true, dest, true, false)
	if !changed || err != aiQueueOK || text != "  second\nline  " {
		t.Fatalf("successful edit = (%q, %v, %v, %v)", text, files, changed, err)
	}
	if len(files) != 1 || files[0] != f1 {
		t.Fatalf("edit did not transfer attachment ownership: %v", files)
	}
	if q.len() != 2 || q.items[0].input != "first" || q.items[1].input != "third" {
		t.Fatalf("queue after edit removal: %+v", q.items)
	}
}

func TestAIQueueHeadReadOnlyAndClear(t *testing.T) {
	dest := aiDestination{hostID: "h1", model: "m1"}
	var q aiQueue
	if got, ok := q.head(dest); ok || got.input != "" || got.files != nil || got.dest != (aiDestination{}) {
		t.Fatalf("empty head = %+v, %v", got, ok)
	}
	q.popHead()
	if q.clear() {
		t.Fatal("clear on empty queue returned true")
	}

	for _, s := range []string{"A", "B", "C"} {
		if err := q.add(s, nil, dest); err != aiQueueOK {
			t.Fatal(err)
		}
	}
	ptrs := slices.Clone(q.items)
	h1, ok1 := q.head(dest)
	h2, ok2 := q.head(dest)
	if !ok1 || !ok2 || h1.input != "A" || h2.input != "A" || q.len() != 3 {
		t.Fatalf("repeated head: %+v/%v %+v/%v len=%d", h1, ok1, h2, ok2, q.len())
	}
	h1.input = "mutated"
	if again, _ := q.head(dest); again.input != "A" {
		t.Fatalf("head did not return value copy: %q", again.input)
	}

	otherDest := dest
	otherDest.hostID = "h2"
	for i := 0; i < 2; i++ {
		if got, ok := q.head(otherDest); ok || got.input != "" || got.files != nil || got.dest != (aiDestination{}) {
			t.Fatalf("mismatched head = %+v, %v", got, ok)
		}
		if q.len() != 3 {
			t.Fatalf("mismatched head dropped items: len=%d", q.len())
		}
		for j, p := range ptrs {
			if q.items[j] != p {
				t.Fatalf("mismatched head changed item %d", j)
			}
		}
	}
	if got, ok := q.head(dest); !ok || got.input != "A" {
		t.Fatalf("original destination head lost after mismatch: %+v %v", got, ok)
	}

	q.popHead()
	if got, ok := q.head(dest); !ok || got.input != "B" || q.len() != 2 {
		t.Fatalf("head after popHead = %+v %v len=%d", got, ok, q.len())
	}
	q.popHead()
	q.popHead()
	q.popHead()
	if q.len() != 0 {
		t.Fatalf("popHead past empty left %d items", q.len())
	}

	if err := q.add("x", nil, dest); err != aiQueueOK {
		t.Fatal(err)
	}
	if !q.clear() || q.len() != 0 {
		t.Fatalf("clear non-empty = len %d", q.len())
	}
	if q.clear() {
		t.Fatal("second clear returned true")
	}
}

func TestAIContextTrackerEstimate(t *testing.T) {
	if q := aiTokenQuarters("你好a"); q != 9 {
		t.Fatalf("aiTokenQuarters(你好a) = %d, want 9", q)
	}
	var one aiContextTracker
	if used, fromProvider := one.tokens([]aiItem{{kind: "user", text: "你好a"}}); used != 3 || fromProvider {
		t.Fatalf("tokens(你好a) = (%d, %v), want (3, false)", used, fromProvider)
	}

	items := []aiItem{
		{kind: "user", text: "abcd"},
		{kind: "text", text: "你好"},
		{kind: "text", text: "hidden text must not count", hidden: true},
		{kind: "user", text: "hidden question must not count", hidden: true},
		{kind: "tool", text: "tool output must not count"},
		{kind: "think", text: "thinking must not count"},
		{kind: "err", text: "error must not count"},
		{kind: "user", text: ""},
		{kind: "text", text: "abcde"},
	}
	// Counted quarters: 4 + 8 + 5 = 17 -> (17+3)/4 = 5.
	var full aiContextTracker
	if used, fromProvider := full.tokens(items); used != 5 || fromProvider {
		t.Fatalf("full estimate = (%d, %v), want (5, false)", used, fromProvider)
	}
	again, _ := full.tokens(items)
	if again != 5 {
		t.Fatalf("repeated completed estimate changed: %d", again)
	}

	// Incremental growth: new items appended and last item's text extended.
	stream := slices.Clone(items[:3])
	var inc aiContextTracker
	inc.tokens(stream)
	stream = append(stream, items[3:]...)
	if got, _ := inc.tokens(stream); got != 5 {
		t.Fatalf("incremental appended estimate = %d, want 5", got)
	}
	if got, _ := inc.tokens(stream); got != 5 {
		t.Fatalf("second incremental read = %d, want 5", got)
	}
	stream[len(stream)-1].text += "fg"
	// Last item now "abcdefg" (7 quarters) instead of "abcde" (5): total 19 quarters -> 5.
	if got, _ := inc.tokens(stream); got != 5 {
		t.Fatalf("extended last item estimate = %d, want 5", got)
	}
	stream[len(stream)-1].text += "h" // 20 quarters -> 5; append one more -> 21 -> 6
	if got, _ := inc.tokens(stream); got != 5 {
		t.Fatalf("7->8 char estimate = %d, want 5", got)
	}
	stream[len(stream)-1].text += "i"
	if got, _ := inc.tokens(stream); got != 6 {
		t.Fatalf("21 quarter estimate = %d, want 6", got)
	}

	// Byte offsets keep multi-byte runes intact across incremental reads.
	multi := []aiItem{{kind: "text", text: "你"}}
	var mt aiContextTracker
	mt.tokens(multi)
	multi[0].text += "好"
	if used, _ := mt.tokens(multi); used != 2 {
		t.Fatalf("multi-byte incremental estimate = %d, want 2", used)
	}

	// Shrink bounds trigger resetEstimate and rescan without touching lastTotal.
	big := []aiItem{
		{kind: "user", text: "aaaaaaaaaaaaaaaa"},
		{kind: "text", text: "bbbbbbbbbbbbbbbb"},
		{kind: "text", text: "cccccccccccccccc"},
	}
	var shrunk aiContextTracker
	shrunk.tokens(big)
	shrunk.lastTotal = 777
	shrunk.reported = false
	if used, _ := shrunk.tokens(big[:1]); used != 4 {
		t.Fatalf("slice shrink rescan = %d, want 4", used)
	}
	shrunk.tokens(big)
	big[2].text = "c"
	if used, _ := shrunk.tokens(big); used != (32+1+3)/4 {
		t.Fatalf("item text shrink rescan = %d, want %d", used, (32+1+3)/4)
	}
	if shrunk.lastTotal != 777 {
		t.Fatalf("estimate cursor fallback changed lastTotal: %d", shrunk.lastTotal)
	}

	// In-place reorder that stays in cursor bounds is handled by resetEstimate.
	// After a full scan index=1, offset=8 (len("abcdabcd")). Swapping leaves
	// offset within the new last item's bytes, so only resetEstimate rewinds it.
	reorder := []aiItem{{kind: "text", text: "中文中文"}, {kind: "text", text: "abcdabcd"}}
	var rt aiContextTracker
	rt.tokens(reorder)
	rt.record(555)
	reorder[0], reorder[1] = reorder[1], reorder[0]
	rt.resetEstimate()
	if rt.index != 0 || rt.offset != 0 || rt.quarters != 0 || rt.lastTotal != 555 || !rt.reported {
		t.Fatalf("resetEstimate touched wrong fields: %+v", rt)
	}
	if used, fromProvider := rt.tokens(reorder); !fromProvider || used != 555 {
		t.Fatalf("reported tokens after resetEstimate = (%d, %v)", used, fromProvider)
	}
	rt.reported, rt.lastTotal = false, 0
	var fresh aiContextTracker
	wantUsed, _ := fresh.tokens(reorder)
	if got, fromProvider := rt.tokens(reorder); fromProvider || got != wantUsed {
		t.Fatalf("estimate after resetEstimate = %d, fresh = %d", got, wantUsed)
	}
}

func TestAIContextTrackerReportedAndIgnore(t *testing.T) {
	items := []aiItem{{kind: "user", text: "abcdefghijklmnop"}} // 16 quarters -> 4 tokens
	var tr aiContextTracker
	tr.record(120)
	if used, ok := tr.tokens(items); used != 120 || !ok {
		t.Fatalf("reported tokens = (%d, %v)", used, ok)
	}
	items = append(items, aiItem{kind: "text", text: "more text that grows"})
	if used, ok := tr.tokens(items); used != 120 || !ok {
		t.Fatalf("reported tokens changed with items = (%d, %v)", used, ok)
	}
	tr.record(0)
	tr.record(-10)
	if used, ok := tr.tokens(items); used != 120 || !ok {
		t.Fatalf("non-positive record overwrote = (%d, %v)", used, ok)
	}
	tr.record(200)
	if used, ok := tr.tokens(items); used != 200 || !ok {
		t.Fatalf("later request did not replace total = (%d, %v)", used, ok)
	}

	tr.invalidateUsage()
	if tr.lastTotal != 0 || tr.reported || !tr.ignore || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("invalidateUsage state: %+v", tr)
	}
	if used, ok := tr.tokens(items); ok || used != 9 {
		t.Fatalf("tokens during ignore = (%d, %v), want (9, false)", used, ok)
	}
	tr.record(999)
	if used, ok := tr.tokens(items); ok || used != 9 {
		t.Fatalf("ignored record leaked = (%d, %v)", used, ok)
	}

	tr.beginTurn()
	if tr.ignore || tr.reported || tr.lastTotal != 0 {
		t.Fatalf("beginTurn state: %+v", tr)
	}
	tr.record(80)
	if used, ok := tr.tokens(items); used != 80 || !ok {
		t.Fatalf("tokens after beginTurn + record = (%d, %v)", used, ok)
	}

	tr.invalidateUsage()
	tr.reset()
	if tr.ignore || tr.reported || tr.lastTotal != 0 || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("reset state: %+v", tr)
	}
	if used, ok := tr.tokens(items); ok || used != 9 {
		t.Fatalf("tokens after reset estimate = (%d, %v), want (9, false)", used, ok)
	}
	tr.record(55)
	if used, ok := tr.tokens(items); used != 55 || !ok {
		t.Fatalf("reset did not restore usage acceptance = (%d, %v)", used, ok)
	}
}

func TestAIContextTrackerLimitAndReset(t *testing.T) {
	var tr aiContextTracker
	if got := tr.limit(nil, "m"); got != 0 {
		t.Fatalf("limit(nil) = %d", got)
	}
	p := &settings.AIProvider{}
	if got := tr.limit(p, "m"); got != 0 {
		t.Fatalf("limit(nil map) = %d", got)
	}
	p.ContextLimits = map[string]int{"m": 128_000}
	if got := tr.limit(p, "m"); got != 128_000 {
		t.Fatalf("limit(m) = %d", got)
	}
	if got := tr.limit(p, "other"); got != 0 {
		t.Fatalf("limit(unset model) = %d", got)
	}

	tr = aiContextTracker{lastTotal: 99, reported: true, ignore: true, index: 4, offset: 12, quarters: 64}
	tr.resetEstimate()
	if tr.lastTotal != 99 || !tr.reported || !tr.ignore || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("resetEstimate state = %+v", tr)
	}
	tr.beginTurn()
	if tr.lastTotal != 0 || tr.reported || tr.ignore || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("beginTurn cleared state = %+v", tr)
	}
	tr = aiContextTracker{lastTotal: 99, reported: true, ignore: true, index: 4, offset: 12, quarters: 64}
	tr.invalidateUsage()
	if tr.lastTotal != 0 || tr.reported || !tr.ignore || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("invalidateUsage cleared state = %+v", tr)
	}
	tr.reset()
	if tr.lastTotal != 0 || tr.reported || tr.ignore || tr.index != 0 || tr.offset != 0 || tr.quarters != 0 {
		t.Fatalf("reset cleared state = %+v", tr)
	}
}
