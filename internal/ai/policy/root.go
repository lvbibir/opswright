package policy

import "strings"

// NewRootEngine grades what an agent types into an SSH host's terminal
// that su or sudo -i made root's, root saying so when it asks: each line
// as sudo would make it, never below Medium. Every other action, and every
// line while root reports false, is graded as NewEngine grades it.
func NewRootEngine(root func() bool) Engine { return rootEngine{root: root} }

type rootEngine struct {
	engine
	root func() bool
}

func (r rootEngine) Classify(a Action, scope Scope) Grade {
	if a.Where != Remote || !strings.EqualFold(strings.TrimSpace(a.Tool), "terminal_send") || r.root == nil || !r.root() {
		return r.engine.Classify(a, scope)
	}
	return asRoot(gradeRemote(a, normalizeScope(scope)).Grade(), "root terminal")
}

// asRoot raises g for an action that runs as root, as sudo would make it,
// never below Medium, with a "permission" category for what was only
// read. why names where the root came from, for the timeline and audit.
// It marks the grade as root's whatever the risk already was, so that a
// Critical command run as root is not shown, reviewed or recorded as an
// ordinary one.
func asRoot(g Grade, why string) Grade {
	g.Root = true
	if Rank(g.Risk) < Rank(RiskMedium) {
		g.Risk = RiskMedium
		if g.Category == "read" || g.Category == "" {
			g.Category = "permission"
		}
		g.Why = strings.TrimSuffix(why+": "+g.Why, ": ")
	}
	return g
}
