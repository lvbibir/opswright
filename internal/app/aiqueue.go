package app

import (
	"slices"
	"strings"
)

const maxAIQueue = 16

type aiQueueError int

const (
	aiQueueOK aiQueueError = iota
	aiQueueEmpty
	aiQueueFull
	aiQueueBytes
	aiQueueStale
	aiQueueDraftBusy
)

// aiDestination identifies where a queued question would be sent. It omits
// the conversation ID: the first turn assigns one after questions queue.
type aiDestination struct {
	hostID   string
	provider string
	model    string
	effort   string
	link     int
	inTerm   bool
}

type aiQueued struct {
	input string
	files []*aiAttach
	dest  aiDestination
}

func (a *App) aiDestOf(c *conn) aiDestination {
	s := c.ai
	p := a.paneProvider(c)
	model := s.model
	if p != nil {
		model = paneModel(c, p)
	}
	return aiDestination{
		hostID:   c.host.ID,
		provider: s.provider,
		model:    model,
		effort:   s.effort,
		link:     s.link,
		inTerm:   s.inTerm,
	}
}

type aiQueue struct {
	items []*aiQueued
}

func (q *aiQueue) len() int { return len(q.items) }

// itemsBytes counts raw attachment payload bytes only; decoded bitmaps are
// not counted again.
func (q *aiQueue) itemsBytes() int64 {
	var total int64
	for _, item := range q.items {
		if item == nil {
			continue
		}
		for _, f := range item.files {
			if f != nil {
				total += int64(len(f.data))
			}
		}
	}
	return total
}

func (q *aiQueue) add(input string, files []*aiAttach, dest aiDestination) aiQueueError {
	if strings.TrimSpace(input) == "" && len(files) == 0 {
		return aiQueueEmpty
	}
	if len(q.items) >= maxAIQueue {
		return aiQueueFull
	}
	var added int64
	for _, f := range files {
		if f != nil {
			added += int64(len(f.data))
		}
	}
	if q.itemsBytes()+added > maxAttachTotal {
		return aiQueueBytes
	}
	q.items = append(q.items, &aiQueued{
		input: input,
		files: cloneAIAttach(files),
		dest:  dest,
	})
	return aiQueueOK
}

func (q *aiQueue) pin() []*aiQueued { return slices.Clone(q.items) }

func (q *aiQueue) rowAvailable(rows []*aiQueued, i int, currentDest aiDestination, extraBlocked bool) bool {
	if extraBlocked || i < 0 || i >= len(rows) || i >= len(q.items) {
		return false
	}
	return rows[i] != nil && q.items[i] == rows[i] && rows[i].dest == currentDest
}

func (q *aiQueue) removeRow(rows []*aiQueued, i int, edit bool, currentDest aiDestination, inputEmpty bool, extraBlocked bool) (text string, files []*aiAttach, changed bool, err aiQueueError) {
	if !q.rowAvailable(rows, i, currentDest, extraBlocked) {
		return "", nil, false, aiQueueStale
	}
	if edit && !inputEmpty {
		return "", nil, false, aiQueueDraftBusy
	}
	removed := q.items[i]
	q.items = slices.Delete(q.items, i, i+1)
	if edit {
		return removed.input, removed.files, true, aiQueueOK
	}
	return "", nil, true, aiQueueOK
}

func (q *aiQueue) head(currentDest aiDestination) (aiQueued, bool) {
	if len(q.items) == 0 || q.items[0] == nil || q.items[0].dest != currentDest {
		return aiQueued{}, false
	}
	return *q.items[0], true
}

func (q *aiQueue) popHead() {
	if len(q.items) == 0 {
		return
	}
	q.items = slices.Delete(q.items, 0, 1)
}

func (q *aiQueue) clear() bool {
	had := len(q.items) > 0
	clear(q.items)
	q.items = nil
	return had
}
