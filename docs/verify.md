# `tln verify` — verdict conflicts and dead rules

`tln verify` searches a ruleset for two kinds of mistakes a test suite only
catches if someone thought to write the test:

- **Conflicts** — a record on which a `block "T"` rule and an `allow "T"` rule
  both fire, and neither verdict is defeated.
- **Dead rules** — a rule that fires on no record the search tries.

```
$ tln verify policy.tln
CONFLICT  "Swap is fine" allows plan.swap_session
          "No swap on rest day" blocks plan.swap_session
          counterexample (shrunk):
            record 1 type "tool_call"
            attr 1 "tool.name" "plan.swap_session"
            attr 1 "day.type" "rest"
DEAD      "Legacy cap" can never fire (no firing found in 8 candidate records)
2 issues
```

for

```tln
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
```

The counterexample is the body of a `.tln.test` `given { … }` block — paste it
into a test to pin the case down once you have decided which rule should win.

Exit code: `0` no issues, `1` issues found, `2` usage or compile error.
`--budget N` sets how many candidate records each search may evaluate (default
4096).

## Semantics

**Conflict.** Two rules, one with `block "T"` and one with `allow "T"` naming
the same `T`, and one record on which the engine returns both verdicts. A
`block` with no target names nothing and conflicts with nothing. Defeasible
resolution runs first, exactly as in `tln run`: if an `overrides` edge between
the two rules (or any rule that matches the record) defeats one of them, that
is the ruleset resolving the clash, not a conflict. Note that `strict` on its
own defeats nothing — only an `overrides` edge does (see
[defeasible.md](./defeasible.md)) — so a strict `block` and a plain `allow` that
both match still conflict.

**Dead rule.** A rule that fired on none of the candidate records. "Fired"
means it gave a verdict or an action after defeasible resolution (a rule with
neither counts as firing when it matches). A rule that matched candidates but
lost resolution on every one is reported as `never fires: every match is
defeated`.

The search is bounded, so a dead rule is *no firing found in N candidate
records*, not a proof that none exists. A conflict, by contrast, comes with a
witness: the engine produced both verdicts on that record.

## How the search works

Verify never interprets a condition itself. It generates candidate records and
runs each one — a single record in a fresh in-memory store — through the real
planner and executor, reading the verdicts and actions the run returns.

1. **Fields.** For the rules under test (the pair for a conflict, the rule for
   a dead-rule search, plus any rule on either end of their `overrides` edges)
   it collects every fact their conditions read, following `is "define"` and
   derived predicates.
2. **Candidate values**, from the literals those conditions compare against:
   - numbers: `v-1`, `v`, `v+1`, and the midpoint between consecutive literals;
   - strings (`==`, `in [...]`, `contains`, …): each literal plus one string that
     matches none of them;
   - booleans: `true` and `false`;
   - every field: *unset* (the fact absent);
   - `type == "x"`: the record types; a record always has one;
   - attribute vs attribute (`attr "amount" <= attr "cap"`, arithmetic like
     `attr "a" > attr "b" * 1.1`): both sides share each other's candidates,
     a small spread (`0, 1, 2`) and the arithmetic's constants, so either order
     is reachable.
3. **Enumeration.** The cartesian product is enumerated in full when it fits
   the budget; otherwise a deterministic, fixed-seed sample of `budget`
   distinct candidates is drawn (reported as `sampled candidate records`). The
   same source always gives the same report.
4. **Shrinking.** Once a conflicting record is found, each fact is dropped, or
   else moved to a simpler candidate value (unset, then booleans, then numbers
   by magnitude, then strings), as long as both verdicts still come back.

Every rule in the file runs on every candidate, searched or not, so a rule
that defeats a searched one still does.

## What is skipped

A single synthetic record can't decide some conditions. Rules using them are
listed as `SKIPPED rule "X": <reason>` and are not counted as issues:

- `when` rules (context / `tool_action`) — no record selector;
- history: `learned_threshold`, `is anomaly`, `correlates_with`, `changed_to`,
  `was ( … ) N <unit> ago`;
- timestamps: `older_than` / `newer_than`, comparisons against `today`;
- conditions over other records: `has`, sequences, `detect "x" matches`;
- builtins other than `upper` / `lower` / `trim`, defines with parameters.

## Library API

Hosts and CI call the same search from Go:

```go
report, err := tln.Verify(src, tln.WithFilename("policy.tln"), tln.WithVerifyBudget(4096))
if err != nil {
    return err // *tln.CompileError for a source that doesn't compile
}
for _, f := range report.Findings {
    switch f.Kind {
    case tln.FindingConflict: // f.Rules = [blocking, allowing], f.Target, f.Counterexample
        fmt.Println(strings.Join(tln.GivenLines(f.Counterexample), "\n"))
    case tln.FindingDead: // f.Rules = [rule], f.Candidates, f.Exhaustive, f.Defeated
    }
}
for _, s := range report.Skipped { /* s.Rule, s.Reason */ }
```

`Counterexample` is a `[]tln.Fact` for record `"1"`: assert it into a store to
reproduce the conflict with `tln.Run`, or render it with `tln.GivenLines`.
