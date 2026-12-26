package testrunner

import (
	"strings"
	"testing"
)

const typedRules = `
attribute "recovery.pct" number where self >= 0 and self <= 100
attribute "day.type" one_of ["quality", "rest"]

rule "Rest day" {
  for records where type == "day" and attr "recovery.pct" < 30
  do set_day_type "day" "rest"
}
`

// A given fact that violates its attribute declaration fails the test with
// a message naming the fixture fact and the declared type — the test does
// not run against data the runtime would reject.
func TestGivenFactViolatingDeclarationFailsTest(t *testing.T) {
	results := runResults(t, typedRules, `
test "impossible recovery" {
  given {
    record 1 type "day"
    attr 1 "recovery.pct" 150
    attr 1 "day.type" "recvery"
  }
  when rule "Rest day"
  expect {
    not flagged 1
  }
}
`)
	if len(results) != 1 || results[0].Passed {
		t.Fatalf("want one failing result, got %+v", results)
	}
	joined := strings.Join(results[0].Errors, "\n")
	for _, want := range []string{
		`given attr 1 "recovery.pct": attribute "recovery.pct" is declared number where self >= 0 and self <= 100: number 150 violates the refinement`,
		`given attr 1 "day.type": attribute "day.type" is declared one_of ["quality", "rest"]: string "recvery" is not one of its values`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
}

func TestGivenFactsConformingToDeclarationsRun(t *testing.T) {
	results := runResults(t, typedRules, `
test "low recovery rests" {
  given {
    record 1 type "day"
    attr 1 "recovery.pct" 20
    attr 1 "day.type" "quality"
    attr 1 "undeclared" "anything"
  }
  when rule "Rest day"
  expect {
    flagged 1
    did 1 set_day_type "day" "rest"
  }
}
`)
	if len(results) != 1 || !results[0].Passed {
		t.Fatalf("want a passing test, got %+v", results)
	}
}
