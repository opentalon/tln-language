package tln_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/opentalon/tln-language/pkg/tln"
)

const verdictSrc = `
rule "Large payments are blocked" {
  for records where type == "tool_call" and attr "tool.name" == "bank.pay" and attr "arg.amount" > 1000
  block "bank.pay"
  reason "payment of {attr.arg.amount} is over the limit"
  priority HIGH
}

rule "Trial accounts need approval" {
  for records where type == "tool_call" and attr "actor.group" == "trial"
  requires approval from role "finance"
  reason "trial account"
}

rule "Reads are fine" {
  for records where type == "tool_call" and attr "tool.read_only" == true
  allow "read"
}
`

// assertCall asserts one call record the way a host (OpenTalon's
// internal/policyfacts) builds it, and runs the rules over it.
func assertCall(t *testing.T, src string, attrs map[string]any) *tln.Result {
	t.Helper()
	ctx := context.Background()
	store := tln.NewMemoryStore()
	facts := []tln.Fact{{RecordID: "1", Attribute: ":record/type", Value: "tool_call"}}
	for k, v := range attrs {
		facts = append(facts, tln.Fact{RecordID: "1", Attribute: ":attr/" + k, Value: v})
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

func TestRun_ExposesVerdicts(t *testing.T) {
	res := assertCall(t, verdictSrc, map[string]any{
		"tool.name":      "bank.pay",
		"tool.read_only": false,
		"arg.amount":     5000.0,
		"actor.group":    "trial",
	})
	want := []tln.Verdict{
		{EntityID: 1, Rule: "Large payments are blocked", Kind: tln.VerdictBlock, Target: "bank.pay",
			Reason: "payment of 5000 is over the limit", Priority: "high"},
		{EntityID: 1, Rule: "Trial accounts need approval", Kind: tln.VerdictRequires, Target: "approval",
			Role: "finance", Reason: "trial account"},
	}
	if !reflect.DeepEqual(res.Verdicts, want) {
		t.Fatalf("Verdicts:\n got %#v\nwant %#v", res.Verdicts, want)
	}
	if got := res.Blocks["Large payments are blocked"].Verdicts; !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("block verdicts differ from run verdicts: %#v", got)
	}
}

func TestRun_VerdictsEmptyNotNil(t *testing.T) {
	res := assertCall(t, verdictSrc, map[string]any{"tool.name": "bank.pay", "arg.amount": 10.0})
	if res.Verdicts == nil || len(res.Verdicts) != 0 {
		t.Fatalf("want an empty, non-nil list, got %#v", res.Verdicts)
	}
}

// A strict rule defeats the verdict of a rule it overrides for the same
// row, exactly as it defeats that rule's actions.
func TestRun_VerdictsDefeasible(t *testing.T) {
	src := `
rule "Block deletions" {
  for records where type == "tool_call" and attr "tool.action" == "delete"
  block "delete"
  priority LOW
}

strict rule "Admins may delete" {
  for records where type == "tool_call" and attr "tool.action" == "delete" and attr "actor.group" == "admin"
  overrides "Block deletions"
  allow "delete"
  priority HIGH
}
`
	res := assertCall(t, src, map[string]any{"tool.action": "delete", "actor.group": "admin"})
	if len(res.Verdicts) != 1 || res.Verdicts[0].Kind != tln.VerdictAllow || !res.Verdicts[0].Strict {
		t.Fatalf("admin: want only the strict allow, got %#v", res.Verdicts)
	}

	res = assertCall(t, src, map[string]any{"tool.action": "delete", "actor.group": "trial"})
	if len(res.Verdicts) != 1 || res.Verdicts[0].Kind != tln.VerdictBlock {
		t.Fatalf("non-admin: want the block, got %#v", res.Verdicts)
	}
}
