package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/icons"
	"github.com/lvbibir/opswright/internal/theme"
	"github.com/lvbibir/opswright/locales"
)

// clearAIQueue empties the pane's queued questions. notify tells the user
// when a non-empty queue was dropped on its behalf.
func (a *App) clearAIQueue(c *conn, notify bool) {
	if c == nil || c.ai == nil {
		return
	}
	had := c.ai.queue.clear()
	if had && notify && !a.closing {
		a.toast(func(m locales.Messages) ui.Toast { return ui.Toast{Title: m.AiQueueCleared()} })
	}
}

// pumpAIQueue sends the head of the queue automatically when nothing stands
// in its way. It never opens a dialog or drops questions except when the
// pane's destination no longer matches what they were queued for.
func (a *App) pumpAIQueue(c *conn) {
	if c == nil || c.ai == nil {
		return
	}
	s := c.ai
	if s.queue.len() == 0 || s.running || s.cancel != nil || s.steer != nil || s.interrupting ||
		s.paused || a.appLocked() || a.closing || a.consent != nil {
		return
	}
	if !a.consented(c.host.ID) || (!a.unlocked() && a.aiNeedsSecrets(c)) {
		return
	}
	item, ok := s.queue.head(a.aiDestOf(c))
	if !ok {
		// The destination moved on: never send old questions to it silently,
		// nor drop only some of them.
		a.clearAIQueue(c, true)
		return
	}
	if a.startAIQuestion(c, item.input, item.files, false) {
		s.queue.popHead()
	}
}

// aiQueueManualReady reports whether choosing Continue on the queue menu can
// do something right away: unlock and pause states that need another action
// first disable it rather than offering a click that does nothing.
func (a *App) aiQueueManualReady(cn *conn) bool {
	return cn != nil && cn.ai != nil && cn.ai.queue.len() > 0 && !cn.ai.running && cn.ai.cancel == nil &&
		cn.ai.steer == nil && !cn.ai.interrupting && !cn.ai.paused && !a.appLocked() && !a.closing &&
		a.consent == nil && (a.unlocked() || !a.aiNeedsSecrets(cn))
}

// resumeAIQueueManual starts the queued questions at the user's request,
// asking first for the host's first-use consent when it was not given yet.
func (a *App) resumeAIQueueManual(cn *conn) {
	if !a.aiQueueManualReady(cn) {
		return
	}
	if !a.consented(cn.host.ID) {
		a.consent = &consentAsk{host: cn.host.ID, conn: cn.id, resumeQueue: true, open: true}
		return
	}
	a.pumpAIQueue(cn)
}

// queueAI adds the composer's draft to the queue. A draft that cannot be
// queued stays in the composer and says why.
func (a *App) queueAI(cn *conn) {
	if cn == nil || cn.ai == nil {
		return
	}
	s := cn.ai
	if s.sendBlocked() || (!s.running && s.queue.len() == 0) || (strings.TrimSpace(s.input) == "" && len(s.attach) == 0) {
		return
	}
	switch errCode := s.queue.add(s.input, s.attach, a.aiDestOf(cn)); errCode {
	case aiQueueOK:
		s.input = ""
		s.attach = nil
		s.gen++
		s.attachGen++
		// Not math.MaxFloat32: see sendAI.
		s.scroll.Y = 1e9
	case aiQueueFull:
		a.toast(func(m locales.Messages) ui.Toast { return ui.Toast{Title: m.AiQueueFull(), Type: "error"} })
	case aiQueueBytes:
		a.toast(func(m locales.Messages) ui.Toast { return ui.Toast{Title: m.AiQueueAttachLimit(), Type: "error"} })
	}
}

// aiQueueControls is the queue's bar above the composer tools, opening its
// menu. While the menu is open its rows stay pinned to the questions that
// were in the queue when it opened, so a turn finishing meanwhile never
// shifts a row under the pointer.
func (a *App) aiQueueControls(c *ui.Context, cn *conn, tok theme.Tokens, m locales.Messages) {
	s := cn.ai
	menuKey := "aiqueue:" + strconv.Itoa(cn.id)
	if a.menu.key != menuKey {
		if s.queue.len() == 0 {
			s.queuePin = nil
			return
		}
		s.queuePin = s.queue.pin()
	}
	rows := s.queuePin
	tip := m.AiQueueCount(strconv.Itoa(s.queue.len()))
	ui.Row(c.Key("aiqueuebar")).FillWidth().Gap(theme.Space(1)).AlignItems(ui.Center).Padding(0, theme.Space(1)).Children(func() {
		ui.Icon(c, icons.Stack.SVG).Size(14, 14).Shrink(0).TextColor(tok.TextMuted)
		ui.Text(c, tip).FontSize(theme.Caption).TextColor(tok.TextMuted).SingleLine().Shrink(1).MinWidth(0)
		a.menuButton(c, menuKey, IconButton{Icon: icons.Stack, Label: tip, Size: Small, Active: a.menu.key == menuKey}, func() []menuEntry {
			return a.aiQueueMenuEntries(m, cn, rows)
		})
	})
}

// aiQueueMenuEntries builds the queue menu over the pinned snapshot rows.
// Every row's Do checks availability again at the moment it runs.
func (a *App) aiQueueMenuEntries(m locales.Messages, cn *conn, rows []*aiQueued) []menuEntry {
	s := cn.ai
	extraBlockedNow := func() bool {
		return s.interrupting || s.steer != nil || a.appLocked() || a.closing || a.page != pageWorkspace || a.conns[cn.id] != cn
	}
	rowOk := func(i int) bool {
		return s.queue.rowAvailable(rows, i, a.aiDestOf(cn), extraBlockedNow())
	}
	out := make([]menuEntry, 0, len(rows)+4)
	for i := range rows {
		title := ""
		if rows[i] != nil {
			title = historySnippetName(strings.TrimSpace(rows[i].input))
			if title == "" && len(rows[i].files) > 0 && rows[i].files[0] != nil {
				title = rows[i].files[0].name
			}
		}
		label := strconv.Itoa(i+1) + " · " + title
		out = append(out, menuEntry{
			Icon: icons.Stack, Label: label, Disabled: !rowOk(i),
			Sub: []menuEntry{
				{Icon: icons.Edit, Label: m.Edit(), Disabled: !rowOk(i) || s.input != "" || len(s.attach) != 0, Do: func() {
					text, files, changed, _ := s.queue.removeRow(rows, i, true, a.aiDestOf(cn), s.input == "" && len(s.attach) == 0, extraBlockedNow())
					if changed {
						s.input, s.attach = text, files
						s.gen++
						s.attachGen++
						a.showPane(cn)
					}
				}},
				{Icon: icons.Delete, Label: m.Delete(), Danger: true, Disabled: !rowOk(i), Do: func() {
					s.queue.removeRow(rows, i, false, a.aiDestOf(cn), s.input == "" && len(s.attach) == 0, extraBlockedNow())
				}},
			},
		})
	}
	out = append(out, menuSep)
	if !s.paused && (!a.consented(cn.host.ID) || (!a.unlocked() && a.aiNeedsSecrets(cn))) {
		out = append(out, menuEntry{Label: m.AiQueuePausedNote(), Disabled: true})
	}
	out = append(out, menuEntry{Icon: icons.Send, Label: m.AiQueueContinue(), Disabled: !a.aiQueueManualReady(cn), Do: func() {
		a.resumeAIQueueManual(cn)
	}})
	return out
}

// aiContextBadge shows the context window's token usage beside the model
// choices, once there is a count to show.
func (a *App) aiContextBadge(c *ui.Context, cn *conn, tok theme.Tokens, m locales.Messages) (el ui.Element) {
	s := cn.ai
	p := a.paneProvider(cn)
	model := s.model
	if p != nil {
		model = paneModel(cn, p)
	}
	limit := s.usage.limit(p, model)
	used, fromProvider := s.usage.tokens(s.items)
	if used <= 0 {
		return
	}
	tip := m.AiContextUsage() + ": " + m.AiContextUsed(strconv.Itoa(used))
	if limit > 0 {
		pct := int(int64(used) * 100 / int64(limit))
		tip += " · " + m.AiContextShare(strconv.Itoa(pct))
	}
	if fromProvider {
		tip += " · " + m.AiContextSourceProvider()
	} else {
		tip += " · " + m.AiContextSourceEstimate()
	}
	col := tok.TextMuted
	if limit > 0 && int64(used)*10 >= int64(limit)*9 {
		col = tok.Warning
	}
	return statusItem(c, "aicontext", icons.CPU, strconv.Itoa(used), tip, col)
}
