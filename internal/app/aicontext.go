package app

import (
	"unicode/utf8"

	"github.com/lvbibir/opswright/internal/settings"
)

type aiContextTracker struct {
	lastTotal               int
	reported                bool
	ignore                  bool
	index, offset, quarters int
}

func (t *aiContextTracker) record(total int) {
	if total <= 0 || t.ignore {
		return
	}
	t.lastTotal = total
	t.reported = true
}

// resetEstimate rewinds only the timeline scan cursor.
func (t *aiContextTracker) resetEstimate() {
	t.index, t.offset, t.quarters = 0, 0, 0
}

func (t *aiContextTracker) beginTurn() {
	t.lastTotal = 0
	t.reported = false
	t.resetEstimate()
	t.ignore = false
}

func (t *aiContextTracker) invalidateUsage() {
	t.lastTotal = 0
	t.reported = false
	t.resetEstimate()
	t.ignore = true
}

func (t *aiContextTracker) reset() {
	t.lastTotal = 0
	t.reported = false
	t.resetEstimate()
	t.ignore = false
}

func (t *aiContextTracker) limit(p *settings.AIProvider, model string) int {
	if p == nil {
		return 0
	}
	return p.ContextLimits[model]
}

func (t *aiContextTracker) tokens(items []aiItem) (used int, fromProvider bool) {
	if t.reported {
		return t.lastTotal, true
	}
	if t.index >= len(items) || t.offset > len(items[t.index].text) {
		t.resetEstimate()
	}
	// Scan to the end of the last item, leaving index on that last item
	// (len(items)-1, not len(items)) and offset at its byte length. Appends
	// then continue from that byte boundary without tripping the bounds check.
	for t.index < len(items) {
		it := &items[t.index]
		if !it.hidden && (it.kind == "user" || it.kind == "text") {
			t.quarters += aiTokenQuarters(it.text[t.offset:])
		}
		if t.index == len(items)-1 {
			t.offset = len(it.text)
			break
		}
		t.index++
		t.offset = 0
	}
	return (t.quarters + 3) / 4, false
}

// aiTokenQuarters estimates one token per four ASCII characters or one
// non-ASCII rune, returning the count in quarters of a token.
func aiTokenQuarters(text string) int {
	n := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r < 0x80 {
			n++
		} else {
			n += 4
		}
		i += size
	}
	return n
}
