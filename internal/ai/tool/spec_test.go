package tool

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestSurfaces pins which tools each surface exposes, in order: the
// built-in assistant's two function sets and the one set an external
// agent reads.
func TestSurfaces(t *testing.T) {
	for _, tc := range []struct {
		where Where
		want  string
	}{
		{BuiltinSSH, "pane_output,list_dir,read_file,search_files,write_file,run_command"},
		{BuiltinTerm, "pane_output,terminal_send,terminal_key"},
		{AgentAPI, "list_groups,list_hosts,connect,run_command,list_sessions,disconnect"},
	} {
		var names []string
		for _, s := range For(tc.where) {
			names = append(names, s.Name)
		}
		if got := strings.Join(names, ","); got != tc.want {
			t.Errorf("For(%d): %s, want %s", tc.where, got, tc.want)
		}
	}
}

// TestSpecsAreWellFormed: every tool has a name, a description, and a
// schema each surface it exposes can read.
func TestSpecsAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range All {
		if s.Name == "" || s.Description == "" {
			t.Fatalf("tool %q: empty name or description", s.Name)
		}
		if seen[s.Name] {
			t.Fatalf("tool %q: defined twice", s.Name)
		}
		seen[s.Name] = true
		for _, w := range []Where{BuiltinSSH, BuiltinTerm, AgentAPI} {
			if s.Exposes&w == 0 {
				continue
			}
			sc := schemaOf(t, s.Schema(w))
			if sc.Type != "object" || sc.AdditionalProperties {
				t.Errorf("%s on %d: %+v", s.Name, w, sc)
			}
			for _, name := range sc.Required {
				if _, ok := sc.Properties[name]; !ok {
					t.Errorf("%s on %d: required %q is not a property", s.Name, w, name)
				}
			}
			for name, p := range sc.Properties {
				if p.Type != "string" && p.Type != "integer" && p.Type != "boolean" {
					t.Errorf("%s on %d: %s has type %q", s.Name, w, name, p.Type)
				}
			}
		}
	}
	if _, ok := Get("run_command"); !ok {
		t.Fatal("run_command is not registered")
	}
	if _, ok := Get("nope"); ok {
		t.Fatal("an unknown tool was found")
	}
}

// TestRunCommandPerSurface: the session_id is the agent's alone and the
// reason is the built-in assistant's alone; both need the command.
func TestRunCommandPerSurface(t *testing.T) {
	s, ok := Get("run_command")
	if !ok {
		t.Fatal("no run_command")
	}
	agent := schemaOf(t, s.Schema(AgentAPI))
	builtin := schemaOf(t, s.Schema(BuiltinSSH))

	if _, ok := agent.Properties["session_id"]; !ok {
		t.Error("the agent's run_command lacks session_id")
	}
	if _, ok := agent.Properties["reason"]; ok {
		t.Error("the agent's run_command has reason")
	}
	if _, ok := builtin.Properties["reason"]; !ok {
		t.Error("the built-in run_command lacks reason")
	}
	if _, ok := builtin.Properties["session_id"]; ok {
		t.Error("the built-in run_command has session_id")
	}
	if !slices.Equal(agent.Required, []string{"session_id", "command"}) {
		t.Errorf("agent required %v", agent.Required)
	}
	if !slices.Equal(builtin.Required, []string{"command"}) {
		t.Errorf("built-in required %v", builtin.Required)
	}
	if *agent.Properties["timeout"].Minimum != 5 || *agent.Properties["timeout"].Maximum != 1800 {
		t.Errorf("timeout bounds %+v", agent.Properties["timeout"])
	}
}

// TestEnums: the values an argument may take reach every surface.
func TestEnums(t *testing.T) {
	connect, _ := Get("connect")
	if got := schemaOf(t, connect.Schema(AgentAPI)).Properties["elevate"].Enum; !slices.Equal(got, []string{"off", "auto", "on"}) {
		t.Errorf("elevate enum %v", got)
	}
	key, _ := Get("terminal_key")
	if got := schemaOf(t, key.Schema(BuiltinTerm)).Properties["key"].Enum; !slices.Equal(got, []string{"enter", "space", "q", "ctrl_c"}) {
		t.Errorf("key enum %v", got)
	}
}

// TestLLMRendersTheSurface: the built-in function set is the Spec, not a
// second copy of it.
func TestLLMRendersTheSurface(t *testing.T) {
	defs := LLM(BuiltinSSH)
	specs := For(BuiltinSSH)
	if len(defs) != len(specs) {
		t.Fatalf("got %d tools for %d specs", len(defs), len(specs))
	}
	for i, d := range defs {
		if d.Name != specs[i].Name || d.Description != specs[i].Description || string(d.Parameters) != string(specs[i].Schema(BuiltinSSH)) {
			t.Fatalf("tool %d does not match its spec", i)
		}
	}
}

// TestCanRootMatchesARootArgument: a tool may ask to run as root only
// when it declares the argument that asks for it.
func TestCanRootMatchesARootArgument(t *testing.T) {
	for _, s := range All {
		asks := slices.ContainsFunc(s.Props, func(p Prop) bool { return p.Name == "as_root" || p.Name == "elevate" })
		if asks != s.CanRoot {
			t.Errorf("%s: CanRoot=%v but asks for root=%v", s.Name, s.CanRoot, asks)
		}
	}
}

type schema struct {
	Type       string `json:"type"`
	Properties map[string]struct {
		Type    string   `json:"type"`
		Enum    []string `json:"enum"`
		Minimum *int     `json:"minimum"`
		Maximum *int     `json:"maximum"`
	} `json:"properties"`
	Required             []string `json:"required"`
	AdditionalProperties bool     `json:"additionalProperties"`
}

func schemaOf(t *testing.T, raw json.RawMessage) schema {
	t.Helper()
	var out schema
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("schema %s: %v", raw, err)
	}
	if out.Properties == nil || out.Required == nil {
		t.Fatalf("schema %s: null properties or required", raw)
	}
	return out
}
