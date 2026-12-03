package app

import (
	"strings"
	"testing"

	"github.com/lvbibir/opswright/internal/ai/agent"
	"github.com/lvbibir/opswright/internal/ai/tool"
	"github.com/lvbibir/opswright/internal/assets"
)

// TestMCPHandlerUsesTheRegistry: the endpoint lists exactly the specs the
// registry exposes, so a tool is named and described in one place.
func TestMCPHandlerUsesTheRegistry(t *testing.T) {
	a, _ := newTestApp(t)
	h := a.mcpHandler("tok")
	specs := tool.For(tool.AgentAPI)
	if len(h.Tools) != len(specs) {
		t.Fatalf("%d tools for %d specs", len(h.Tools), len(specs))
	}
	for i, s := range specs {
		got := h.Tools[i]
		if got.Name != s.Name || got.Description != s.Description || string(got.Schema) != string(s.Schema(tool.AgentAPI)) {
			t.Errorf("tool %d: %s does not match its spec %s", i, got.Name, s.Name)
		}
		if got.Call == nil {
			t.Errorf("tool %q has no implementation", got.Name)
		}
	}
	// A tool both surfaces expose is described once, so the two can never
	// drift apart.
	builtin := map[string]string{}
	for _, d := range agent.ToolDefsFor(agent.TargetSSH) {
		builtin[d.Name] = d.Description
	}
	for _, got := range h.Tools {
		if want, ok := builtin[got.Name]; ok && want != got.Description {
			t.Errorf("%s: the MCP and built-in descriptions differ", got.Name)
		}
	}
}

// TestMCPMayRootOnlyRootCapableTools: an agent's root request is refused
// on any tool the registry does not mark CanRoot, before the host is
// looked at; the two that may ask reach the host check instead.
func TestMCPMayRootOnlyRootCapableTools(t *testing.T) {
	a, _ := newTestApp(t)
	h, err := a.store.Add(assets.Host{Name: "web", Address: "127.0.0.1", User: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.mcpMayRoot("list_hosts", h); err == nil || !strings.Contains(err.Error(), "cannot run as root") {
		t.Fatalf("a tool with no root argument was not refused: %v", err)
	}
	for _, name := range []string{"connect", "run_command"} {
		if err := a.mcpMayRoot(name, h); err == nil || strings.Contains(err.Error(), "cannot run as root") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
