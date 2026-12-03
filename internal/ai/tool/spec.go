// Package tool is the one definition of every tool Opswright puts in
// front of a model: the built-in assistant's tools and the tools an
// external agent reaches over MCP, the open API or the skill. A Spec
// names a tool, says which surfaces expose it and declares its
// arguments; a surface renders it and never restates it.
package tool

import "encoding/json"

// Where is a surface that exposes tools. The built-in assistant has two,
// depending on what a pane reaches, and an external agent has one.
// Values combine.
type Where int

const (
	// BuiltinSSH is the built-in assistant on an SSH host: its files and
	// commands over channels of its own.
	BuiltinSSH Where = 1 << iota
	// BuiltinTerm is the built-in assistant typing into a linked
	// terminal: a Telnet or serial device, a shell on this computer, or
	// an SSH host worked on through its own terminal.
	BuiltinTerm
	// AgentAPI is the MCP endpoint, the open API and the skill an
	// external agent reads. They expose one tool set.
	AgentAPI
)

// Prop is one argument of a tool.
type Prop struct {
	Name string
	// Type is the JSON Schema type: "string", "integer" or "boolean".
	Type        string
	Description string
	// Enum, when set, is the only values the argument may take.
	Enum []string
	// Min and Max bound an integer argument, when set.
	Min, Max *int
	// Required marks an argument the caller must give.
	Required bool
	// Only, when set, exposes the argument on that surface alone, as
	// run_command's session_id (the MCP session) or its reason (the
	// built-in assistant's approval card).
	Only Where
}

// Spec is one tool.
type Spec struct {
	Name        string
	Description string
	// Exposes is the surfaces the tool is available on.
	Exposes Where
	// Props are the arguments, in the order they are declared.
	Props []Prop
	// CanRoot says the tool may ask to run as root: connect's elevate and
	// run_command's as_root. Every other tool runs as the login user, and
	// a root request on one is refused before any host is touched.
	CanRoot bool
}

// PropsFor is the arguments surface w sees, in declared order: a
// property another surface alone uses is left out.
func (s Spec) PropsFor(w Where) []Prop {
	out := make([]Prop, 0, len(s.Props))
	for _, p := range s.Props {
		if p.Only != 0 && p.Only&w == 0 {
			continue
		}
		out = append(out, p)
	}
	return out
}

// jsonSchema and jsonProperty are the wire shape of an argument list.
// Field order is fixed, so the same Spec always renders the same bytes.
type jsonSchema struct {
	Type                 string                  `json:"type"`
	Properties           map[string]jsonProperty `json:"properties"`
	Required             []string                `json:"required"`
	AdditionalProperties bool                    `json:"additionalProperties"`
}

type jsonProperty struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Minimum     *int     `json:"minimum,omitempty"`
	Maximum     *int     `json:"maximum,omitempty"`
}

// Schema is the JSON Schema of the tool as surface w sees it.
func (s Spec) Schema(w Where) json.RawMessage {
	out := jsonSchema{
		Type:                 "object",
		Properties:           map[string]jsonProperty{},
		Required:             []string{},
		AdditionalProperties: false,
	}
	for _, p := range s.PropsFor(w) {
		out.Properties[p.Name] = jsonProperty{Type: p.Type, Description: p.Description, Enum: p.Enum, Minimum: p.Min, Maximum: p.Max}
		if p.Required {
			out.Required = append(out.Required, p.Name)
		}
	}
	// The structs above hold nothing json.Marshal can refuse.
	b, _ := json.Marshal(out)
	return b
}
