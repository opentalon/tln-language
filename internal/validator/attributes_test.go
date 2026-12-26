package validator

import "testing"

const attrDecls = `
attribute "recovery.pct" number where self >= 0 and self <= 100
attribute "sleep.hours"  number where self >= 0 and self <= 24
attribute "day.type"     one_of ["quality", "steady", "eased", "recovery", "rest"]
attribute "checkin.sick" bool
attribute "athlete.name" string
attribute "due"          date
attribute "level"        one_of [1, 2, 3]
`

func ruleWhere(cond string) string {
	return attrDecls + `
rule "X" {
  for records where ` + cond + `
  do set_day_type "day" "rest"
}`
}

func TestTypedAttributesAcceptWellTypedConditions(t *testing.T) {
	for _, cond := range []string{
		`attr "recovery.pct" > 50 and attr "recovery.pct" <= 100`,
		`attr "recovery.pct" >= 0`,
		`attr "recovery.pct" == 100`,
		`attr "day.type" == "rest" and attr "day.type" != "quality"`,
		`attr "day.type" in ["rest", "eased"]`,
		`attr "checkin.sick" == true`,
		`attr "athlete.name" starts_with "A"`,
		`attr "due" <= today + 7 days and attr "due" >= "2024-01-01"`,
		`attr "recovery.pct" > attr "sleep.hours"`,
		`attr "level" >= 2`,
		`attr "undeclared" > 1000`,
	} {
		mustClean(t, ruleWhere(cond))
	}
}

func TestTypedAttributesRejectIllTypedConditions(t *testing.T) {
	for cond, want := range map[string]string{
		// interval reasoning against the refinement range
		`attr "recovery.pct" > 150`:  `can never be true: attribute "recovery.pct" is declared number where self >= 0 and self <= 100, so "recovery.pct" is between 0 and 100`,
		`150 < attr "recovery.pct"`:  `can never be true`,
		`attr "recovery.pct" < 0`:    `can never be true`,
		`attr "recovery.pct" == 101`: `can never be true`,
		`attr "recovery.pct" != -1`:  `is always true`,
		// one_of membership
		`attr "day.type" == "recvery"`:          `"recvery" is not one of its values`,
		`attr "day.type" != "recvery"`:          `is always true`,
		`attr "day.type" in ["rest", "recvry"]`: `lists a value the attribute can never hold`,
		`attr "level" > 3`:                      `no value of attribute "level"`,
		// literal of the wrong type
		`attr "checkin.sick" == "yes"`:     `attribute "checkin.sick" is declared bool, got string "yes"`,
		`attr "recovery.pct" == "high"`:    `is declared number`,
		`attr "athlete.name" > 3`:          `compares with a value of the wrong type`,
		`attr "due" == "soon"`:             `is declared date, got string "soon"`,
		`attr "recovery.pct" <= today`:     `compares with a date`,
		`attr "checkin.sick" > true`:       `orders a bool attribute`,
		`attr "recovery.pct" contains "x"`: `string match to a non-string attribute`,
		// attr vs attr
		`attr "recovery.pct" == attr "athlete.name"`: `compares incompatible types`,
	} {
		mustError(t, ruleWhere(cond), want)
	}
}

func TestTypedAttributeDeclarationErrors(t *testing.T) {
	for src, want := range map[string]string{
		"attribute \"a\" number\nattribute \"a\" string":    `attribute "a" is declared more than once (first declared at line 1)`,
		`attribute "a" bool where self == true`:             "`where` is only allowed on number, string and date",
		`attribute "a" one_of ["x"] where self == "x"`:      "`where` is only allowed",
		`attribute "a" number where attr "b" > 1`:           "may only reference `self` and literals",
		`attribute "a" number where other > 1`:              "may only reference `self` and literals",
		`attribute "a" string where self contains "x"`:      "only comparisons, `in [...]` and and/or/not are allowed",
		`attribute "a" number where self > "x"`:             `got string "x"`,
		`attribute "a" number where self > 10 and self < 5`: "admits no value",
		`attribute "a" date where self >= "someday"`:        `got string "someday"`,
	} {
		mustError(t, src, want)
	}
	mustClean(t, `attribute "a" number where self >= 0 and self <= 10 or self == 99
attribute "b" string where self in ["x", "y"] and self != ""
attribute "c" date where self >= "2020-01-01" and self <= today
attribute "d" number where not self < 0`)
}

// TestTypedAttributesCheckOtherBlocks reaches the condition sites outside
// rule selectors: constraint requires, `on change ... to` targets.
func TestTypedAttributesCheckOtherBlocks(t *testing.T) {
	mustError(t, attrDecls+`
constraint "c" {
  for records where type == "day"
  require attr "day.type" in ["rest", "off"]
  on_violation reject
}`, `lists a value the attribute can never hold`)
	mustError(t, attrDecls+`
on change attr "recovery.pct" to 200 {
  workflow "W"
}
workflow "W" {
  step "s" { tool "t" "x" { } }
}`, `the change target can never occur`)
}
