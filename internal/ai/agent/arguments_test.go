package agent

import (
	"github.com/lvbibir/opswright/internal/ai/llm"
	"testing"
)

func TestInvalidToolArgumentsDoNotAuthorizeOrRead(t *testing.T) {
	for _, raw := range []string{`{`, `null`, `[]`, `{}`, `{"path":"/x"}`, `{"path":"/x","content":null}`, `{"path":"/x","content":42}`, `{"path":"/x","content":"ok","unknown":1}`} {
		t.Run(raw, func(t *testing.T) {
			tools := &fakeTools{}
			gate := &recordGate{allow: true}
			session := New(Config{Tools: tools, Gate: gate})
			var events []Event
			if err := session.execOne(t.Context(), llm.ToolCall{ID: "w", Name: "write_file", Arguments: raw}, collect(&events)); err != nil {
				t.Fatal(err)
			}
			if len(tools.calls) != 0 || tools.readPath != "" || len(gate.actions) != 0 || len(events) != 1 || events[0].Tool.Run || events[0].Tool.Exit != 1 {
				t.Fatalf("tools=%v gate=%v events=%v", tools.calls, gate.actions, events)
			}
		})
	}
	if _, err := toolArguments("write_file", `{"path":"/x","content":""}`); err != nil {
		t.Fatalf("explicit empty write rejected: %v", err)
	}
}

// TestBooleanToolArgument: a boolean argument (run_command's as_root) is
// accepted and reaches the gate as a root action, and a value that is not
// a boolean is refused before anything runs.
func TestBooleanToolArgument(t *testing.T) {
	fields, err := toolArguments("run_command", `{"command":"id -u","as_root":true}`)
	if err != nil || fields["as_root"] != true {
		t.Fatalf("as_root: %v %v", fields, err)
	}
	if act := actionFor("run_command", fields); !act.Root {
		t.Fatalf("the action is not flagged root: %+v", act)
	}
	for _, raw := range []string{`{"command":"id -u","as_root":"yes"}`, `{"command":"id -u","as_root":null}`, `{"command":"id -u","as_root":1}`} {
		if _, err := toolArguments("run_command", raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	// The gate hears the root flag, so it can ask before running.
	gate := &recordGate{allow: true}
	session := New(Config{Tools: &fakeTools{}, Gate: gate})
	var events []Event
	if err := session.execOne(t.Context(), llm.ToolCall{ID: "c", Name: "run_command", Arguments: `{"command":"id -u","as_root":true}`}, collect(&events)); err != nil {
		t.Fatal(err)
	}
	if len(gate.actions) != 1 || !gate.actions[0].Root {
		t.Fatalf("gate actions %+v", gate.actions)
	}
}

func TestConfigureRedactsExistingHistory(t *testing.T) {
	const secret = "AKIA0000000000000000"
	model := &scriptModel{replies: []llm.Message{{Content: "ok"}, {Content: "ok"}}}
	session := New(Config{Model: model, Gate: &recordGate{allow: true}})
	if err := session.Turn(t.Context(), secret, HostMeta{}, "", nil); err != nil {
		t.Fatal(err)
	}
	session.Configure(&recordGate{allow: true}, true, nil)
	if err := session.Turn(t.Context(), "next "+secret, HostMeta{}, "", nil); err != nil {
		t.Fatal(err)
	}
	for _, message := range model.reqs[1].Messages {
		if message.Content == secret || message.Content == "next "+secret {
			t.Fatal("unredacted history sent")
		}
	}
}
