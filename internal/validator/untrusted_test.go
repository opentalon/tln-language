package validator

import (
	"strings"
	"testing"

	"github.com/opentalon/tln-language/internal/diagnostic"
)

const explainEnrich = `
enrich "Explain" {
  for records where type == "day"
  stale_after 12 hours
  tool "llm" "explain" { day_type attr "day.type" }
  update attr "day.explanation" from result.text
}
`

func TestUntrustedDirectReadInRule(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
rule "Bad" {
  for records where type == "day" and attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}`, `rule "Bad" reads day.explanation, written from untrusted server "llm"`)
}

func TestUntrustedNoDeclarationNoError(t *testing.T) {
	mustClean(t, explainEnrich+`
rule "Fine" {
  for records where type == "day" and attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}`)
}

func TestUntrustedOtherServerNoError(t *testing.T) {
	mustClean(t, `untrusted "chat"`+explainEnrich+`
rule "Fine" {
  for records where attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}`)
}

func TestUntrustedDisplayUsesAllowed(t *testing.T) {
	mustClean(t, `untrusted "llm"`+explainEnrich+`
rule "Show" {
  for records where type == "day"
  do show_note "day" attr "day.explanation"
  reason "{attr.day.explanation}"
}

detect "Label" {
  for records where type == "day"
  flag matching items
  label "{attr.day.explanation}"
}

recommend "Suggest" {
  when attr "day.type" == "rest"
  suggest "{attr.day.explanation}"
}`)
}

func TestUntrustedReadViaDefine(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
define "restful" {
  attr "day.explanation" contains "rest"
}

rule "Bad" {
  for records where type == "day" and is "restful"
  do set_day_type "day" "rest"
}`, `read via define "restful"`)
}

func TestUntrustedReadViaDerive(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
derive restful(v) {
  for records where attr "day.explanation" contains "rest"
}

detect "Bad" {
  for records where restful(v)
  flag matching items
}`, `detect "Bad" reads day.explanation, written from untrusted server "llm"`)
}

func TestUntrustedPropagatesThroughEnrich(t *testing.T) {
	src := `untrusted "llm"` + explainEnrich + `
enrich "Score" {
  for records where type == "day"
  stale_after 12 hours
  tool "scorer" "score" { text attr "day.explanation" }
  update attr "day.score" from result.score
}

rule "Bad" {
  for records where attr "day.score" > 3
  do set_day_type "day" "rest"
}`
	mustError(t, src, `rule "Bad" reads day.score, written from untrusted server "llm"`)
	mustError(t, src, `day.score ← enrich "Score" ← day.explanation ← enrich "Explain" (tool "llm")`)
}

func TestUntrustedPropagatesThroughEnrichSelector(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
enrich "Lookup" {
  for records where attr "day.explanation" == "holiday"
  stale_after 12 hours
  tool "calendar" "lookup" { day attr "day.type" }
  update attr "day.holiday" from result.name
}

constraint "Bad" {
  for records where type == "day"
  require attr "day.holiday" != "x"
  on_violation warn
}`, `constraint "Bad" reads day.holiday`)
}

func TestUntrustedWorkflowToolUnaffected(t *testing.T) {
	mustClean(t, `untrusted "llm"

workflow "Ask" {
  step "explain" {
    tool "llm" "explain" { q "why" }
  }
}

rule "Fine" {
  for records where attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}`)
}

func TestUntrustedOnChangeTrigger(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
detect "Notice" {
  for records where type == "day"
  flag matching items
}

on change attr "day.explanation" {
  detect "Notice"
}`, `reads day.explanation, written from untrusted server "llm"`)
}

func TestUntrustedMLFeatures(t *testing.T) {
	mustError(t, `untrusted "llm"`+explainEnrich+`
classify "Kind" {
  for records where type == "day"
  features [attr "day.type", attr "day.explanation"]
  trained_on records where type == "labeled_day"
  label_attr "kind"
  label "{class}"
}`, `classify "Kind" reads day.explanation`)
}

func TestUntrustedEmptyName(t *testing.T) {
	mustError(t, `untrusted ""`, "non-empty server name")
}

func TestUntrustedDuplicateWarns(t *testing.T) {
	diags := pipeline(t, `untrusted "llm"
untrusted "llm"`)
	if diags.HasErrors() {
		t.Fatalf("duplicate declaration should not error:\n%v", diags)
	}
	if !hasWarning(diags, "already declared untrusted") {
		t.Fatalf("expected duplicate warning, got:\n%v", diags)
	}
}

func hasWarning(diags diagnostic.List, sub string) bool {
	for _, d := range diags {
		if d.Severity == diagnostic.Warning && strings.Contains(d.Message, sub) {
			return true
		}
	}
	return false
}
