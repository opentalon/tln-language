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

// A bare identifier reads the attribute of that name, so it is checked the
// same as `attr "x"` — unless the block binds the name itself.
func TestTypedAttributesCheckBareIdentifiers(t *testing.T) {
	mustError(t, `attribute "status" one_of ["active", "retired"]
rule "R" {
  for records where status == "recvery"
  do tag "r"
}`, `"recvery" is not one of its values`)
	mustClean(t, `attribute "avg_use" number where self >= 0
detect "D" {
  for records where type == "depot"
  calculate avg_use from records where type == "usage" of attr "amount" average
  having avg_use < -5
  flag matching items
}`)
}

// The condition sites outside walkBlockConditions: workflow step guards,
// remediate if / while, detect calculate where, and combine / cluster /
// find-similar selectors.
func TestTypedAttributesCheckEveryConditionSite(t *testing.T) {
	const bad = `attr "day.type" == "recvery"`
	for name, src := range map[string]string{
		"workflow step guard": `workflow "W" {
  step "s" {
    when ` + bad + `
    tool "t" "x" { }
  }
}`,
		"remediate if": `detect "D" {
  for records where type == "day"
  flag matching items
  remediate {
    if ` + bad + ` {
      tool "t" "x" { }
    }
  }
}`,
		"detect calculate": `detect "D" {
  for records where type == "depot"
  calculate n from records where ` + bad + ` count
  having n > 1
  flag matching items
}`,
		"combine": `combine "C" {
  for records where ` + bad + `
  minimize attr "cost"
  return id
}`,
		"cluster": `cluster "K" {
  for records where ` + bad + `
  by attr "x"
}`,
		"find similar": `find similar "S" {
  for records where ` + bad + `
  to attr "id"
  within 0.2
}`,
	} {
		t.Run(name, func(t *testing.T) {
			mustError(t, attrDecls+src, `"recvery" is not one of its values`)
		})
	}
}

// Whether a literal satisfies a `today`-relative refinement depends on the
// day the program runs, so the validator does not reject it at compile
// time; kind is still checked.
func TestTypedAttributesTimeDependentRefinementNotCheckedAtCompileTime(t *testing.T) {
	const decl = `attribute "due" date where self <= today + 30 days
`
	mustClean(t, decl+`rule "R" {
  for records where attr "due" == "2999-01-01"
  do tag "r"
}`)
	mustError(t, decl+`rule "R" {
  for records where attr "due" == "soon"
  do tag "r"
}`, `is declared date`)
}

func TestTypedAttributesDateMembership(t *testing.T) {
	const decl = `attribute "due" date where self in ["2024-01-01", "2024-02-01"]
`
	mustClean(t, decl+`rule "R" {
  for records where attr "due" == "2024-01-01"
  do tag "r"
}`)
	mustError(t, decl+`rule "R" {
  for records where attr "due" == "2024-03-01"
  do tag "r"
}`, `can never be true`)
}

// Declarations inside a module are global attribute names: they are
// checked, conflict like top-level ones, and type rules anywhere.
func TestTypedAttributesInModule(t *testing.T) {
	mustError(t, `module "m" {
  export attribute "pct" number where self >= 0 and self <= 100
}
rule "R" {
  for records where attr "pct" > 150
  do tag "r"
}`, `can never be true`)
	mustError(t, `module "m" {
  export attribute "pct" number
  export attribute "pct" string
}`, `is declared more than once`)
}

func TestTypedAttributeRefinementCallsAreChecked(t *testing.T) {
	for src, want := range map[string]string{
		`attribute "x" string where self == bogus("a")`:    `unknown function "bogus"`,
		`attribute "x" string where upper(self, 1) == "A"`: `upper expects 1 argument(s), got 2`,
	} {
		mustError(t, src, want)
	}
	mustClean(t, `attribute "x" string where length(self) <= 40 and lower(self) != "n/a"`)
}

// A name bound at a condition site — a define parameter, a for-each
// variable, a calculate result — is not an attribute read there, and only
// there: the same name elsewhere in the block is still the attribute.
func TestTypedAttributesBoundNamesAreScopedPerSite(t *testing.T) {
	mustClean(t, `attribute "status" one_of ["active", "retired"]
define "d" (status) {
  status == "other"
}`)
	mustClean(t, `attribute "f" one_of ["quality", "rest"]
define "d" {
  for each f in ["x", "y"] {
    f == "other"
  }
}`)
	mustError(t, `attribute "channel" one_of ["email", "sms"]
detect "D" {
  for records where channel == "wrong"
  flag matching items
  remediate {
    for each channel in ["a"] {
      tool "t" "x" { }
    }
  }
}`, `"wrong" is not one of its values`)
	mustError(t, `attribute "avg_use" number where self >= 0 and self <= 100
detect "D" {
  for records where avg_use > 150
  calculate avg_use from records where type == "usage" of attr "x" average
  flag matching items
}`, `can never be true`)
}

func TestTypedAttributesCheckNestedPredictTrainedOn(t *testing.T) {
	mustError(t, `attribute "day.type" one_of ["quality", "rest"]
detect "D" {
  for records where type == "day"
  predict features [attr "x"] trained_on records where attr "day.type" == "recvery"
  flag matching items
}`, `"recvery" is not one of its values`)
}
