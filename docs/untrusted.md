# Untrusted servers (`untrusted`)

An LLM is good at explaining a decision and bad at being accountable for one.
`untrusted` lets a program use an LLM's output for what it is good at — text a
person reads — while the compiler proves that no rule, trigger, or ML block
ever *decides* on it. **The LLM talks, it can't decide.**

```tln
untrusted "llm"

enrich "Explain" {
  for records where type == "day"
  stale_after 12 hours
  tool "llm" "explain" { day_type attr "day.type" }
  update attr "day.explanation" from result.text
}

rule "Show the explanation" {
  for records where type == "day" and attr "day.type" == "rest"
  do show_note "day" attr "day.explanation"     // ok: passing text to the app
  reason "{attr.day.explanation}"               // ok: display
}

rule "Bad" {
  for records where type == "day" and attr "day.explanation" contains "rest"
  do set_day_type "day" "rest"
}
```

```
error: rule "Bad" reads day.explanation, written from untrusted server "llm"
  hint: taint: day.explanation ← enrich "Explain" (tool "llm"); untrusted output
        may only be displayed (templates, do arguments), not decided on
```

## Syntax

```
untrusted "<server>"
```

A bodyless top-level declaration naming a tool server (the first string of a
`tool "<server>" "<tool>"` call). Declare as many as you need; repeating one is
a warning, an empty name is an error. A library and the file importing it may
both declare the same server.

## What is tainted

1. Every `update attr X` of an `enrich` whose tool server is untrusted.
2. Every `update attr` of an `enrich` whose **selector or tool arguments** read
   a tainted attribute — feeding LLM text to a scorer does not launder it. This
   is computed to a fixed point, so chains of any length are caught, and the
   hint shows the chain:

   ```
   taint: day.score ← enrich "Score" ← day.explanation ← enrich "Explain" (tool "llm")
   ```

## Decision vs display

A **decision** read of a tainted attribute is a compile error. A decision is
anything that chooses *whether* or *which*:

- every condition — selectors, `when`, `having`, `require`, calculate `where`,
  workflow step `when`, `remediate` `if` / `while` / `for each` — including
  conditions reached through `is "define"` and derived predicates `p(v)`;
- every input a block computes its verdict from — ML `features`, `trained_on`,
  `label_attr`, decide `ask`, cluster `by`, similar / related `to` and `seeds`,
  forecast `series`, combine objectives / `subject_to` / `coordinates`,
  calculate `of`, detect `same <attr>`, rule `every … on`, `model` features,
  state-machine `state_attr`, guards and invariants;
- `on change attr X` triggers on a tainted `X`.

A **display** read is allowed:

- `label`, `reason`, `suggest` templates and logger messages;
- `do` action arguments — the host receives the text, the rule's firing was
  decided by trusted conditions;
- combine `return` columns;
- tool arguments (an enrich reading a tainted attribute just propagates the
  taint).

The full per-block table is in the [spec, §12.16](./spec/v0.2.md#1216-untrusted).

## Limits

Only `enrich` writes create taint. A `workflow` step that calls an untrusted
server, and records a `collect` stores from one, are not tracked — a workflow
step's result is a value inside that workflow, not a fact other blocks read.
