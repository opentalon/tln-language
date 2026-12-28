# Typed attributes

An `attribute` declaration gives one attribute a type — optionally refined
by a condition over its value. tln then catches conditions that can never
be true, test fixtures that describe impossible data, and facts a host
tries to assert that don't fit.

```tln
attribute "recovery.pct" number where self >= 0 and self <= 100
attribute "sleep.hours"  number where self >= 0 and self <= 24
attribute "day.type"     one_of ["quality", "steady", "eased", "recovery", "rest"]
attribute "checkin.sick" bool
attribute "athlete.name" string

rule "Rest when depleted" {
  for records where attr "recovery.pct" > 150       // error: never true
    and attr "day.type" == "recvery"                // error: not a day.type value
  do set_day_type "day" "rest"
}
```

```
error: plan.tln:7:1: in "Rest when depleted": `attr "recovery.pct" > 150` can never be true:
  attribute "recovery.pct" is declared number where self >= 0 and self <= 100,
  so "recovery.pct" is between 0 and 100
error: plan.tln:7:1: in "Rest when depleted": `attr "day.type" == "recvery"` can never be true:
  attribute "day.type" is declared one_of ["quality", "steady", "eased", "recovery", "rest"]:
  string "recvery" is not one of its values
```

## Syntax

```
attribute "<name>" <type> [ where <condition over self> ]
```

| Type             | Accepts                                                              |
| ---------------- | -------------------------------------------------------------------- |
| `number`         | any number                                                           |
| `string`         | any string                                                           |
| `bool`           | `true` / `false`                                                     |
| `date`           | a date, or a string in RFC 3339 or `YYYY-MM-DD` form                 |
| `one_of [ ... ]` | exactly one of the listed string, number or bool literals           |

The `where` refinement is a condition over `self`, the value being
checked. It works on `number`, `string` and `date` attributes (a `one_of`
already lists every allowed value) and can use comparisons, `in [...]` /
`not in [...]`, and `and` / `or` / `not`, with `self`, literals, `today`
and date arithmetic as operands:

```tln
attribute "athlete.name" string where self != ""
attribute "zone"         number where self in [1, 2, 3, 4, 5]
attribute "plan.start"   date   where self >= "2024-01-01" and self <= today + 365 days
```

Rules:

- Declarations have no braces; each ends where its type or refinement
  ends. They may sit at top level or inside a `module` (`export attribute
  ...`). An attribute name is a fact key, global to the program, so a
  module's declaration keeps its unqualified name and types that attribute
  everywhere.
- One declaration per attribute, across modules too — a second one is a
  compile error.
- Undeclared attributes stay untyped. A program without declarations
  behaves exactly as it did before.
- `attribute`, `number`, `string`, `bool`, `date`, `one_of` and `self` are
  not reserved words. `attribute` is only special at the start of a block
  followed by a string, so existing programs that use any of these names as
  identifiers keep working.

## Where violations are caught

### 1. At compile time

`tln build`, `tln test` and every API that compiles a program check each
condition that reads a declared attribute, as `attr "name"` or as a bare
identifier (`status == "active"`). A bare identifier bound where the
condition sits is not an attribute read: a define's parameters and its
`for each` variable inside that body, a `calculate` result in `having`, a
recommend `when` and remediate conditions, and a remediate `for each`
variable inside its body. Selectors and `calculate ... where` run before any
calculation, so there a bare name is always the attribute. The check covers:

- rule, detect, recommend, define, predict, classify, decide, forecast,
  related, derive, enrich, combine, cluster and `find similar` selectors;
- detect `having`, `calculate ... where` and nested `predict ... trained_on`,
  recommend `calculate ... where`;
- `remediate` `if` / `while` conditions;
- workflow step `when` guards;
- `constraint` `for` / `require`, state-machine guards and invariants;
- `on change attr "x" to <literal>`.

| Mistake                                                   | Example                                          |
| --------------------------------------------------------- | ------------------------------------------------ |
| literal of the wrong type                                 | `attr "checkin.sick" == "yes"`                   |
| `==` / `!=` / `in` / `not in` with a value outside the type | `attr "day.type" == "recvery"`, `attr "sleep.hours" in [8, 30]` |
| ordering that the refinement makes impossible             | `attr "recovery.pct" > 150`                      |
| ordering a bool                                           | `attr "checkin.sick" > true`                     |
| string match on a non-string                              | `attr "recovery.pct" contains "1"`               |
| comparing two declared attributes of different types      | `attr "recovery.pct" == attr "athlete.name"`     |

The declarations themselves are checked too: an unknown type, a refinement
on `bool` / `one_of`, a refinement that reads anything other than `self`, a
call to an unknown function or with the wrong number of arguments
(`self == bogus("a")`), a literal of the wrong type inside the refinement,
and numeric bounds that leave no value (`self > 10 and self < 5`).

**How the impossibility check works.** For a `number` declaration, tln takes
the refinement's top-level `and`-joined bounds of the form `self OP number`
(either side) and intersects them into a range — `self >= 0 and self <= 100`
gives "between 0 and 100". A comparison against a number literal is an error
when the set it selects doesn't overlap the range. Any other part of the
refinement (`or`, `not`, `!=`, membership) is ignored for this purpose; that
only widens the range, so the check never reports a comparison that could be
true. A refinement with no simple bounds skips the check. Equality and
membership are checked exactly, by running the literal through the full
declaration.

**Refinements that read the clock.** When a refinement uses `today`,
`now()` or `days_until(...)`, whether a literal satisfies it depends on the
day the program runs, not the day it compiles. For such an attribute the
compile-time check tests only the type and `one_of` membership, so
`attr "due" == "2030-01-01"` under `where self <= today + 30 days` compiles.
Test fixtures and `Session.Assert` still apply the full refinement, at the
moment they run.

Only conditions are checked. `do` arguments and `reason` templates are not.

### 2. In test fixtures

A `given { attr N "x" value }` fact in a `.tln.test` file that violates its
declaration fails that test, with one message per offending fact. The test
does not run against data the runtime would reject:

```
FAIL impossible recovery
  given attr 1 "recovery.pct": attribute "recovery.pct" is declared number
  where self >= 0 and self <= 100: number 150 violates the refinement
```

### 3. On `Session.Assert`

`Session.Assert` checks every fact against its declaration before writing
anything. The attribute may be named `"x"` or in the store's `":attr/x"`
form. If any fact fails, the call returns a `*tln.FactTypeError`, nothing
from that call is asserted, and no on-block fires. Its `Violations` lists
every failure as a message; `Facts` lists the same failures as
`FactViolation{RecordID, Attribute, Value, Reason}`, so a host can handle
each rejected fact without parsing text:

```
tln: Assert rejected: 1 fact(s) violate attribute declarations:
  record "42": attribute "day.type" is declared one_of ["quality", "rest"]:
  string "recvery" is not one of its values
```

The check guards the host's `Session.Assert` boundary only. These are **not**
checked:

- facts already in a store passed to `NewSession` or `Run` via
  `WithFactStore` (a hydrated snapshot was checked when it was first
  asserted; a host-managed store is the host's responsibility),
- facts written with `tln.Seed`,
- facts the program writes itself (`enrich` updates, `collect` results).

A list-valued fact — a slice or array of any element type, such as
`[]any`, `[]string` or `[]float64` — is checked element by element: every
element of a list stored under a `string` attribute must be a string.

## Relation to `constraint`

A `constraint` block is a per-record invariant with a selector and a chosen
violation mode (`reject` / `warn` / `quarantine`) — it can relate several
attributes of one record. An `attribute` declaration types a single
attribute everywhere it appears, and the compiler uses it to check the
program's own conditions. Use declarations for "what values this attribute
can have" and constraints for "what must hold across a record". Both
evaluate conditions with the same evaluator.
