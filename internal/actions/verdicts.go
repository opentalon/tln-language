package actions

import (
	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/template"
)

// Verdict kinds: what a rule's outcome clause says about a matched row.
const (
	VerdictBlock    = "block"
	VerdictAllow    = "allow"
	VerdictRequires = "requires"
)

// Verdict is the outcome a rule's `block`, `allow` or `requires` clause
// gives one matched row. Like an action it is data for the host: tln
// blocks, allows and approves nothing itself.
//
// Target is what the clause names — the action of `block "x"` / `allow
// "x"`, the requirement of `requires "x"`. Role is set for `requires
// approval from role "r"`. Reason is the rule's reason rendered against
// the row, empty when the rule gives none.
type Verdict struct {
	EntityID int
	Rule     string
	Kind     string
	Target   string
	Role     string
	Reason   string
	Priority string
	Strict   bool
}

// HasVerdict reports whether a rule carries an outcome clause.
func HasVerdict(rule *ast.RuleBlock) bool {
	return rule != nil && (rule.Block != nil || rule.Allow != nil || rule.Requires != nil)
}

// Verdicts resolves a rule's outcome clause for every matched row, rows in
// the order given. A rule without one gives no verdicts.
func Verdicts(rule *ast.RuleBlock, rows []Row) []Verdict {
	if !HasVerdict(rule) {
		return nil
	}
	base := Verdict{Rule: rule.Name, Priority: priorityName(rule.Priority), Strict: rule.Strict}
	switch {
	case rule.Block != nil:
		base.Kind, base.Target = VerdictBlock, *rule.Block
	case rule.Allow != nil:
		base.Kind, base.Target = VerdictAllow, *rule.Allow
	default:
		base.Kind, base.Target = VerdictRequires, rule.Requires.What
		if rule.Requires.Approval != nil {
			base.Target, base.Role = "approval", rule.Requires.Approval.Role
		}
	}
	out := make([]Verdict, 0, len(rows))
	for _, row := range rows {
		v := base
		v.EntityID = row.ID
		if rule.Reason != nil {
			v.Reason = template.Render(*rule.Reason, row.Ctx)
		}
		out = append(out, v)
	}
	return out
}

// ReferencedVerdictAttrs lists the bare attribute names a rule's reason
// interpolates, so the runtime can fetch them before rendering it.
func ReferencedVerdictAttrs(rule *ast.RuleBlock) []string {
	if !HasVerdict(rule) || rule.Reason == nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for _, node := range rule.Reason.Nodes {
		ref, ok := node.(*ast.RefNode)
		if !ok {
			continue
		}
		if name := templateRefAttr(ref.Path); name != "" && name != "id" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// ResolveVerdicts drops the verdicts of rules that lost defeasible
// resolution for their row, exactly as [Resolve] drops their actions: a
// `strict` rule or an `overrides` clause silences what the loser decided,
// not just what it would have done.
func ResolveVerdicts(verdicts []Verdict, matched map[int][]*ast.RuleBlock) (kept []Verdict, warnings []string) {
	winners, warnings := defeasibleWinners(matched)
	kept = make([]Verdict, 0, len(verdicts))
	for _, v := range verdicts {
		if names, ok := winners[v.EntityID]; ok && !names[v.Rule] {
			continue
		}
		kept = append(kept, v)
	}
	return kept, warnings
}

func priorityName(p *ast.Priority) string {
	if p == nil {
		return ""
	}
	switch *p {
	case ast.PriorityLow:
		return "low"
	case ast.PriorityMedium:
		return "medium"
	case ast.PriorityHigh:
		return "high"
	case ast.PriorityCritical:
		return "critical"
	}
	return ""
}
