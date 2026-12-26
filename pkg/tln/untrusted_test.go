package tln_test

import (
	"strings"
	"testing"

	"github.com/opentalon/tln-language/pkg/tln"
)

const untrustedExplain = `
untrusted "llm"

enrich "Explain" {
  for records where type == "day"
  stale_after 12 hours
  tool "llm" "explain" { day_type attr "day.type" }
  update attr "day.explanation" from result.text
}
`

// TestCheck_UntrustedDecisionRejected: a rule deciding on text an untrusted
// server wrote fails at compile time — "the LLM talks, it can't decide".
func TestCheck_UntrustedDecisionRejected(t *testing.T) {
	err := tln.Check(untrustedExplain + `
rule "Bad" {
  for records where type == "day" and attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}`)
	ce, ok := err.(*tln.CompileError)
	if !ok {
		t.Fatalf("expected *CompileError, got %T: %v", err, err)
	}
	if ce.Stage != "validate" {
		t.Errorf("Stage: got %q, want validate", ce.Stage)
	}
	want := `rule "Bad" reads day.explanation, written from untrusted server "llm"`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err.Error(), want)
	}
}

// TestCheck_UntrustedDisplayAllowed: passing the explanation on to the app
// (a `do` argument, a reason template) is talking, not deciding.
func TestCheck_UntrustedDisplayAllowed(t *testing.T) {
	err := tln.Check(untrustedExplain + `
rule "Show" {
  for records where type == "day" and attr "day.type" == "rest"
  do show_note "day" attr "day.explanation"
  reason "{attr.day.explanation}"
}`)
	if err != nil {
		t.Fatalf("display use should compile: %v", err)
	}
}
