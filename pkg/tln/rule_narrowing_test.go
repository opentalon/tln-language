package tln_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/opentalon/tln-language/pkg/tln"
)

// A rule condition the FactQuery can't express — arithmetic, an ML
// condition — narrows the rows the rule fires on, the same as in a detect.

const arithRuleSrc = `
rule "Over the cap" {
  for records where type == "tool_call" and attr "arg.load" > attr "week.load" * 1.1
  block "plan.set_weekly_load"
}
`

func TestRun_RuleArithmeticConditionNarrows(t *testing.T) {
	cases := []struct {
		name  string
		attrs map[string]any
		fires bool
	}{
		{"above", map[string]any{"arg.load": 300.0, "week.load": 234.0}, true},
		{"below", map[string]any{"arg.load": 100.0, "week.load": 234.0}, false},
		{"left side unset", map[string]any{"week.load": 234.0}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := assertCall(t, arithRuleSrc, c.attrs)
			if got := len(res.Verdicts) == 1; got != c.fires {
				t.Fatalf("fired = %v, want %v (verdicts %+v)", got, c.fires, res.Verdicts)
			}
		})
	}
}

// Under two-valued semantics an unset attribute makes the comparison false,
// so a negated comparison holds — the answer the FactQuery gives.
func TestRun_RuleNegatedArithmeticOverUnsetAttrHolds(t *testing.T) {
	src := `
rule "Not over the cap" {
  for records where type == "tool_call" and not attr "arg.load" > attr "week.load" * 1.1
  allow "plan.set_weekly_load"
}
`
	res := assertCall(t, src, map[string]any{"week.load": 234.0})
	if len(res.Verdicts) != 1 {
		t.Fatalf("verdicts = %+v, want one allow", res.Verdicts)
	}
}

// days asserts one "day" record per recovery value, ids from 1.
func runDays(t *testing.T, src string, recovery ...float64) *tln.Result {
	t.Helper()
	ctx := context.Background()
	store := tln.NewMemoryStore()
	var facts []tln.Fact
	for i, r := range recovery {
		id := fmt.Sprint(i + 1)
		facts = append(facts,
			tln.Fact{RecordID: id, Attribute: ":record/type", Value: "day"},
			tln.Fact{RecordID: id, Attribute: ":attr/recovery.pct", Value: r},
		)
	}
	if err := store.Assert(ctx, facts); err != nil {
		t.Fatalf("Assert: %v", err)
	}
	res, err := tln.Run(ctx, src, tln.WithFactStore(store))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return res
}

const thresholdRuleSrc = `
rule "Low recovery" {
  for records where type == "day"
    and attr "recovery.pct" < learned_threshold p10 of attr "recovery.pct" over last 60 days
  do set_day_type "day" "recovery"
}

rule "Every day" {
  for records where type == "day"
  do log_day "day"
}
`

func TestRun_RuleLearnedThresholdNarrows(t *testing.T) {
	res := runDays(t, thresholdRuleSrc, 70, 72, 68, 71, 69, 73, 30)
	var low []int
	for _, a := range res.Actions {
		if a.Rule == "Low recovery" {
			low = append(low, a.EntityID)
		}
	}
	if len(low) != 1 || low[0] != 7 {
		t.Fatalf("Low recovery fired on %v, want only entity 7", low)
	}
}

// Too little history to learn a threshold: the rule does not fire, and the
// rest of the program still runs.
func TestRun_RuleLearnedThresholdTooLittleHistoryFailsClosed(t *testing.T) {
	res := runDays(t, thresholdRuleSrc, 30)
	var low, every int
	for _, a := range res.Actions {
		switch a.Rule {
		case "Low recovery":
			low++
		case "Every day":
			every++
		}
	}
	if low != 0 {
		t.Fatalf("Low recovery fired %d times on one day of history, want 0", low)
	}
	if every != 1 {
		t.Fatalf("Every day fired %d times, want 1", every)
	}
}
