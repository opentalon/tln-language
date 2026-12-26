package tln_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/opentalon/tln-language/pkg/tln"
)

const verifyPolicySrc = `
rule "Swap is fine" {
  for records where type == "tool_call" and attr "tool.name" == "plan.swap_session"
  allow "plan.swap_session"
}

rule "No swap on rest day" {
  for records where type == "tool_call"
    and attr "tool.name" == "plan.swap_session"
    and attr "day.type" == "rest"
  block "plan.swap_session"
}

rule "Legacy cap" {
  for records where type == "tool_call" and attr "arg.load" > 10 and attr "arg.load" < 5
  block "plan.set_weekly_load"
}
`

func verify(t *testing.T, src string, opts ...tln.Option) *tln.VerifyReport {
	t.Helper()
	report, err := tln.Verify(src, opts...)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return report
}

func kinds(r *tln.VerifyReport) []tln.FindingKind {
	var out []tln.FindingKind
	for _, f := range r.Findings {
		out = append(out, f.Kind)
	}
	return out
}

func TestVerify_ConflictWithShrunkCounterexample(t *testing.T) {
	r := verify(t, verifyPolicySrc)
	if got := kinds(r); !reflect.DeepEqual(got, []tln.FindingKind{tln.FindingConflict, tln.FindingDead}) {
		t.Fatalf("findings = %v, want conflict then dead: %+v", got, r.Findings)
	}
	c := r.Findings[0]
	if !reflect.DeepEqual(c.Rules, []string{"No swap on rest day", "Swap is fine"}) || c.Target != "plan.swap_session" {
		t.Fatalf("conflict = %+v", c)
	}
	want := []string{
		`record 1 type "tool_call"`,
		`attr 1 "tool.name" "plan.swap_session"`,
		`attr 1 "day.type" "rest"`,
	}
	if got := tln.GivenLines(c.Counterexample); !reflect.DeepEqual(got, want) {
		t.Fatalf("counterexample:\n got %q\nwant %q", got, want)
	}
}

// The counterexample is a real witness: asserted as-is, both verdicts
// come back from an ordinary run.
func TestVerify_CounterexampleReproduces(t *testing.T) {
	c := verify(t, verifyPolicySrc).Findings[0]
	attrs := map[string]any{}
	for _, f := range c.Counterexample {
		if name, ok := strings.CutPrefix(f.Attribute, ":attr/"); ok {
			attrs[name] = f.Value
		}
	}
	res := assertCall(t, verifyPolicySrc, attrs)
	if len(res.Verdicts) != 2 {
		t.Fatalf("verdicts = %+v, want the block and the allow", res.Verdicts)
	}
}

func TestVerify_DeadRule(t *testing.T) {
	d := verify(t, verifyPolicySrc).Findings[1]
	if d.Kind != tln.FindingDead || !reflect.DeepEqual(d.Rules, []string{"Legacy cap"}) {
		t.Fatalf("dead = %+v", d)
	}
	if !d.Exhaustive || d.Candidates == 0 || d.Defeated {
		t.Fatalf("dead search = %+v, want an exhaustive search over some candidates", d)
	}
}

func TestVerify_DeadRuleSampledOverBudget(t *testing.T) {
	r := verify(t, verifyPolicySrc, tln.WithVerifyBudget(3))
	d := r.Findings[len(r.Findings)-1]
	if d.Kind != tln.FindingDead || d.Exhaustive || d.Candidates > 3 {
		t.Fatalf("dead = %+v, want a sampled search of at most 3", d)
	}
}

func TestVerify_OverridesDefeatsConflict(t *testing.T) {
	for _, strict := range []string{"", "strict "} {
		src := `
rule "Block deletions" {
  for records where type == "tool_call" and attr "tool.action" == "delete"
  block "delete"
  priority LOW
}

` + strict + `rule "Admins may delete" {
  for records where type == "tool_call" and attr "tool.action" == "delete" and attr "actor.group" == "admin"
  overrides "Block deletions"
  allow "delete"
  priority HIGH
}
`
		if r := verify(t, src); len(r.Findings) != 0 {
			t.Fatalf("%q: findings = %+v, want none", strict, r.Findings)
		}
	}
}

// Without an overrides edge nothing is defeated, strict or not — the
// engine returns both verdicts, so verify reports it.
func TestVerify_StrictWithoutOverridesStillConflicts(t *testing.T) {
	src := `
strict rule "Never on conflicts" {
  for records where type == "pr" and attr "pr.mergeable" == false
  block "merge"
}

rule "Small PRs merge" {
  for records where type == "pr" and attr "pr.lines" < 50
  allow "merge"
}
`
	r := verify(t, src)
	if got := kinds(r); !reflect.DeepEqual(got, []tln.FindingKind{tln.FindingConflict}) {
		t.Fatalf("findings = %+v", r.Findings)
	}
	want := []string{`record 1 type "pr"`, `attr 1 "pr.mergeable" false`, `attr 1 "pr.lines" 49`}
	if got := tln.GivenLines(r.Findings[0].Counterexample); !reflect.DeepEqual(got, want) {
		t.Fatalf("counterexample:\n got %q\nwant %q", got, want)
	}
}

func TestVerify_DisjointConditionsDoNotConflict(t *testing.T) {
	src := `
rule "Large payments are blocked" {
  for records where type == "tool_call" and attr "arg.amount" > 1000
  block "bank.pay"
}

rule "Small payments are fine" {
  for records where type == "tool_call" and attr "arg.amount" <= 1000
  allow "bank.pay"
}
`
	if r := verify(t, src); len(r.Findings) != 0 {
		t.Fatalf("findings = %+v, want none", r.Findings)
	}
}

// Attribute-vs-attribute comparisons get shared candidate values, so the
// two sides can be ordered either way.
func TestVerify_AttrVsAttrConflict(t *testing.T) {
	src := `
rule "Within the cap" {
  for records where type == "claim" and attr "amount" <= attr "cap"
  allow "approve"
}

rule "Large claims" {
  for records where type == "claim" and attr "amount" > 100
  block "approve"
}
`
	r := verify(t, src)
	if got := kinds(r); !reflect.DeepEqual(got, []tln.FindingKind{tln.FindingConflict}) {
		t.Fatalf("findings = %+v", r.Findings)
	}
	want := []string{`record 1 type "claim"`, `attr 1 "amount" 101`, `attr 1 "cap" 101`}
	if got := tln.GivenLines(r.Findings[0].Counterexample); !reflect.DeepEqual(got, want) {
		t.Fatalf("counterexample:\n got %q\nwant %q", got, want)
	}
}

// A rule only ever matched where an overriding rule also matches never
// fires: dead, flagged as defeated.
func TestVerify_AlwaysDefeatedRuleIsDead(t *testing.T) {
	src := `
rule "Generic block" {
  for records where type == "tool_call" and attr "tool.action" == "delete"
  block "delete"
}

rule "Shadowed" {
  for records where type == "tool_call" and attr "tool.action" == "delete" and attr "actor.group" == "admin"
  block "delete"
  priority LOW
}

rule "Admins" {
  for records where type == "tool_call" and attr "actor.group" == "admin"
  overrides "Shadowed"
  allow "delete"
  priority HIGH
}
`
	r := verify(t, src)
	var dead []tln.Finding
	for _, f := range r.Findings {
		if f.Kind == tln.FindingDead {
			dead = append(dead, f)
		}
	}
	if len(dead) != 1 || dead[0].Rules[0] != "Shadowed" || !dead[0].Defeated {
		t.Fatalf("dead = %+v, want Shadowed, defeated", dead)
	}
}

func TestVerify_SkipsHistoryRules(t *testing.T) {
	src := `
rule "Low recovery" {
  for records where type == "day" and attr "recovery.pct" < learned_threshold p10 of attr "recovery.pct" over last 30 days
  block "plan.hard_session"
}

detect "Odd consumption" {
  for records where type == "stock_item" and attr "weekly" is anomaly compared_to last 12 weeks
  flag matching items
}

rule "Context gated" {
  when tool_action contains "delete"
  block "delete"
}
`
	r := verify(t, src)
	if len(r.Findings) != 0 || r.Checked != 0 {
		t.Fatalf("report = %+v, want nothing checked, no findings", r)
	}
	if len(r.Skipped) != 2 || r.Skipped[0].Rule != "Low recovery" ||
		!strings.Contains(r.Skipped[0].Reason, "learned_threshold") ||
		r.Skipped[1].Rule != "Context gated" || !strings.Contains(r.Skipped[1].Reason, "when") {
		t.Fatalf("skipped = %+v", r.Skipped)
	}
}

func TestVerify_CompileError(t *testing.T) {
	if _, err := tln.Verify(`rule "x" {`); err == nil {
		t.Fatal("want a compile error")
	} else if _, ok := err.(*tln.CompileError); !ok {
		t.Fatalf("want *tln.CompileError, got %T", err)
	}
}
