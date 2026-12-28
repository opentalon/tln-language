package tln_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/opentalon/tln-language/pkg/tln"
)

const typedSessionSrc = `
attribute "current_stock" number where self >= 0
attribute "status" one_of ["active", "retired"]

on change attr "current_stock" to 0 {
  workflow "Refill stock"
}
workflow "Refill stock" {
  step "create_refill" {
    tool "timly" "create-order" { quantity 50 }
  }
}`

// Session.Assert rejects a batch containing a fact that violates its
// attribute declaration, asserts none of the batch, and fires nothing.
func TestSession_AssertRejectsFactViolatingDeclaration(t *testing.T) {
	ctx := context.Background()
	caller := newCaller()
	s, err := tln.NewSession(typedSessionSrc, tln.WithToolResolver(caller))
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer s.Close()

	firings, err := s.Assert(ctx, []tln.Fact{
		{RecordID: "1", Attribute: "current_stock", Value: 0},        // valid, would fire
		{RecordID: "1", Attribute: "status", Value: "actve"},         // not in one_of
		{RecordID: "2", Attribute: ":attr/current_stock", Value: -3}, // store spelling, below range
	})
	var typeErr *tln.FactTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("want *FactTypeError, got %v", err)
	}
	if len(typeErr.Violations) != 2 {
		t.Fatalf("want 2 violations, got %v", typeErr.Violations)
	}
	if v := typeErr.Facts; len(v) != 2 || v[0].RecordID != "1" || v[0].Attribute != "status" || v[0].Value != "actve" ||
		v[1].RecordID != "2" || v[1].Attribute != ":attr/current_stock" || !strings.Contains(v[1].Reason, "violates the refinement") {
		t.Fatalf("structured violations = %+v", v)
	}
	msg := err.Error()
	for _, want := range []string{
		`record "1": attribute "status" is declared one_of ["active", "retired"]: string "actve" is not one of its values`,
		`record "2": attribute "current_stock" is declared number where self >= 0: number -3 violates the refinement`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error missing %q:\n%s", want, msg)
		}
	}
	if len(firings) != 0 || len(caller.calls) != 0 {
		t.Fatalf("a rejected Assert must fire nothing, got %d firings, %d calls", len(firings), len(caller.calls))
	}
	if snap := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("a rejected Assert must write nothing, store holds %v", snap)
	}

	// The valid fact alone goes through and fires as usual.
	firings, err = s.Assert(ctx, []tln.Fact{
		{RecordID: "1", Attribute: "current_stock", Value: 5},
		{RecordID: "1", Attribute: "status", Value: "active"},
		{RecordID: "1", Attribute: "untyped", Value: []any{"anything", 1}},
	})
	if err != nil {
		t.Fatalf("valid Assert: %v", err)
	}
	if _, err := s.Assert(ctx, []tln.Fact{{RecordID: "1", Attribute: "current_stock", Value: 0}}); err != nil {
		t.Fatalf("valid Assert: %v", err)
	}
	if len(caller.calls) != 1 {
		t.Fatalf("stock-out should fire the workflow once, got %d calls (firings %v)", len(caller.calls), firings)
	}
}

// Without declarations nothing is checked — existing programs keep
// accepting any value.
func TestSession_AssertWithoutDeclarationsIsUnchecked(t *testing.T) {
	s, err := tln.NewSession(refillSrc, tln.WithToolResolver(newCaller()))
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer s.Close()
	if _, err := s.Assert(context.Background(), []tln.Fact{{RecordID: "1", Attribute: "current_stock", Value: "lots"}}); err != nil {
		t.Fatalf("untyped Assert should pass, got %v", err)
	}
}

// RunTests reports a violating given fact as a failed test, and compiling
// a program with an impossible comparison fails with a *CompileError.
func TestTypedAttributesInRunTestsAndCheck(t *testing.T) {
	rules := `
attribute "recovery.pct" number where self >= 0 and self <= 100
rule "Rest" {
  for records where type == "day" and attr "recovery.pct" < 30
  do rest "day"
}`
	results, err := tln.RunTests(rules, `
test "bad fixture" {
  given {
    record 1 type "day"
    attr 1 "recovery.pct" 150
  }
  when rule "Rest"
  expect { not flagged 1 }
}`)
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	if len(results) != 1 || results[0].Passed || !strings.Contains(strings.Join(results[0].Errors, "\n"), "number 150 violates the refinement") {
		t.Fatalf("want the fixture rejected, got %+v", results)
	}

	_, err = tln.NewSession(`
attribute "recovery.pct" number where self >= 0 and self <= 100
rule "Never" {
  for records where attr "recovery.pct" > 150
  do rest "day"
}`)
	var ce *tln.CompileError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), `"recovery.pct" is between 0 and 100`) {
		t.Fatalf("want a compile error for the impossible comparison, got %v", err)
	}
}
