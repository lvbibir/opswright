package app

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/lvbibir/opswright/internal/layout"
	"github.com/lvbibir/opswright/internal/session"
	"github.com/lvbibir/opswright/locales"
	"golang.org/x/crypto/ssh"
)

// procsExec answers the usage panel's script with two processes whose
// CPU time grows by a different amount each reading; anything else fails.
type procsExec struct{ reads atomic.Int32 }

func (p *procsExec) run(ch ssh.Channel, cmd string) int {
	if !strings.Contains(cmd, "/proc/stat") || !strings.Contains(cmd, "read_bytes") {
		return 1
	}
	n := uint64(p.reads.Add(1))
	stat := func(pid int, name string, ticks, rss uint64) string {
		return fmt.Sprintf("%d (%s) S 0 1 1 0 -1 0 0 0 0 0 %d 0 0 0 20 0 1 0 100 1000 %d", pid, name, ticks, rss)
	}
	out := "K 4096\n" +
		fmt.Sprintf("C cpu %d 0 0 0 0 0 0 0 0 0\n", n*200) +
		"C cpu0 0 0 0 0 0 0 0 0 0 0\nC cpu1 0 0 0 0 0 0 0 0 0 0\n" +
		"M MemTotal: 8000000 kB\nU 0 root\nU 1000 demo\n" +
		fmt.Sprintf("P 1000 0 %d %s\n", n*4096, stat(42, "busyloop", n*80, 1000)) +
		fmt.Sprintf("P 0 - - %s\n", stat(7, "idled", n*2, 50000))
	io.WriteString(ch, out)
	return 0
}

// TestUsagePanel: the usage panel lists the server's processes, takes
// their CPU and disk from two readings, sorts by any column and filters.
func TestUsagePanel(t *testing.T) {
	ex := &procsExec{}
	srv := startMetricSrv(t, ex.run)
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	connected(t, a, tt, srv)
	mustClick(t, tt, "Process Usage")
	tt.Frame()
	if !a.toolHere(layout.Usage) {
		t.Fatal("the pane did not open")
	}
	waitFor(t, tt, "the processes", func() bool { return tt.HasText("busyloop") && tt.HasText("2 processes") })
	waitFor(t, tt, "the CPU", func() bool {
		tt.Advance(usageFirst)
		return tt.HasText("80.0%")
	})
	// 80 ticks of 100 a CPU; 4 KiB written in the second the clock moved.
	if !tt.HasText("2.0%") || !tt.HasText("195.3M") {
		t.Errorf("texts %q", tt.Texts())
	}
	names := func() []string {
		var got []string
		for _, s := range tt.Texts() {
			if s == "busyloop" || s == "idled" {
				got = append(got, s)
			}
		}
		return got
	}
	if got := names(); len(got) != 2 || got[0] != "busyloop" {
		t.Fatalf("by CPU: %v", got)
	}
	a.usage.sort = ui.SortOrder{Column: "mem", Descending: true}
	tt.Frame()
	if got := names(); len(got) != 2 || got[0] != "idled" {
		t.Fatalf("by memory: %v", got)
	}

	a.usage.filter = "busy"
	tt.Frame()
	if tt.HasText("idled") || !tt.HasText("1 process") {
		t.Fatalf("filter: %q", tt.Texts())
	}
}

// TestUsagePanelNotLinux: a server without /proc is told, and not asked
// again.
func TestUsagePanelNotLinux(t *testing.T) {
	var runs atomic.Int32
	srv := startMetricSrv(t, func(ch ssh.Channel, cmd string) int {
		if strings.Contains(cmd, "read_bytes") {
			runs.Add(1)
			return 3
		}
		return 1
	})
	a, tt := newTestApp(t)
	connected(t, a, tt, srv)
	a.ShowTool(layout.Usage)
	tt.Frame()
	waitFor(t, tt, "the note", func() bool { return tt.HasText("only Linux servers") })
	tt.Advance(3 * usageEvery)
	if n := runs.Load(); n != 1 {
		t.Fatalf("read %d times", n)
	}
}

// TestUsagePanelLocalShell: a local shell that runs in a Unix environment
// is read on this computer itself: the pane's source is the pane, there is
// no server behind it, and the processes are this computer's. Windows has
// no such shell but a WSL distribution, whose argv and gate the session
// package tests, and which is verified on Windows itself.
func TestUsagePanelLocalShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this computer's own shell is a Unix shell only off Windows")
	}
	withShells(t, session.Shell{ID: "/bin/sh", Name: "sh", Path: "/bin/sh", Unix: true})
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	id, err := a.OpenLocalTerminal()
	cn := shellPane(t, a, id, err)
	waitFor(t, tt, "connected", func() bool { return cn.s.Status().State == session.Connected })

	src, r := a.toolSource(cn)
	if src != cn || r == nil {
		t.Fatalf("source %v, runner %v", src, r)
	}
	if note := a.usageNote(locales.In("en"), cn, src, r); note != "" {
		t.Fatalf("the usage panel is refused: %q", note)
	}
	a.ShowTool(layout.Usage)
	tt.Frame()
	waitFor(t, tt, "this computer's processes", func() bool {
		if a.usage == nil {
			return false
		}
		for _, p := range a.usage.procs {
			if p.PID == os.Getpid() {
				return true
			}
		}
		return false
	})
}

// TestUsageNoteLocalShellWithoutUnix: a local shell with no Unix
// environment (a Windows shell) runs none of the panels' scripts, and the
// pane says so rather than reading nothing. It needs no shell to run: the
// note comes before anything is asked of it.
func TestUsageNoteLocalShellWithoutUnix(t *testing.T) {
	withShells(t, session.Shell{ID: "pwsh", Name: "PowerShell", Path: "/bin/sh"})
	a, tt := newTestApp(t)
	id, err := a.OpenLocalTerminal()
	cn := shellPane(t, a, id, err)

	src, r := a.toolSource(cn)
	if src != nil || r != nil {
		t.Fatalf("source %v, runner %v", src, r)
	}
	if note := a.usageNote(locales.In("en"), cn, src, r); note != locales.In("en").MonitorLocal() {
		t.Fatalf("note %q", note)
	}
	a.ShowTool(layout.Usage)
	tt.Frame()
	if !tt.HasText(locales.In("en").MonitorLocal()) {
		t.Fatalf("the pane did not say why: %q", tt.Texts())
	}
}

// TestUsagePanelLocalShellAIPane: an assistant pane on a local shell has no
// session of its own, so the panels read the terminal beside it rather than
// taking the pane for a shell: the runner needs no session, but the panel's
// bookkeeping does.
func TestUsagePanelLocalShellAIPane(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this computer's own shell is a Unix shell only off Windows")
	}
	withShells(t, session.Shell{ID: "/bin/sh", Name: "sh", Path: "/bin/sh", Unix: true})
	a, tt := newTestApp(t)
	tt.SetSize(1400, 900)
	id, err := a.OpenLocalTerminal()
	term := shellPane(t, a, id, err)
	waitFor(t, tt, "connected", func() bool { return term.s.Status().State == session.Connected })

	a.ToggleAI()
	tt.Frame()
	var ai *conn
	for _, c := range a.conns {
		if c.kind == layout.AI {
			ai = c
		}
	}
	if ai == nil || ai.s != nil {
		t.Fatalf("assistant pane %+v", ai)
	}
	if tab, p := a.ws.Locate(ai.id); tab != nil && p != nil {
		tab.Focus = p.ID
	}
	tt.Frame()
	if a.focused() != ai {
		t.Fatalf("focused %v, want the assistant", a.focused())
	}

	src, r := a.toolSource(ai)
	if src != term || r == nil {
		t.Fatalf("source %v, runner %v", src, r)
	}
	if note := a.usageNote(locales.In("en"), ai, src, r); note != "" {
		t.Fatalf("the usage panel is refused: %q", note)
	}
	a.ShowTool(layout.Usage)
	tt.Frame()
	waitFor(t, tt, "this computer's processes", func() bool {
		return a.usage != nil && len(a.usage.procs) > 0
	})
}
