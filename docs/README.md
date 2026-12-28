# tln documentation

## Language

- **[Language Specification v0.2](./spec/v0.2.md)** — canonical syntax +
  semantics reference. Start here.
- **[REPL walkthrough](./repl.md)** — interactive exploration with `:eval`,
  `:trace`, and an end-to-end insurance-claims example.
- **[FactStore](./factstore.md)** — the database abstraction, structured
  `Query`, MemoryStore, and the `--store=memory` flag.
- **[Observability](./observability.md)** — structured logging,
  `--log-format` / `--log-level` flags, and `on { logger.info "…" }`
  execution.
- **[Optimizers](./optimizers/README.md)** — when to use Pareto vs GA vs
  ILP vs ACO; worked examples; combine block reference.
- **[Actions](./actions.md)** — `do <verb> <args>` clauses on rules: what the
  engine hands the host to carry out, and the `did` / `did_not` test assertions.
- **[Untrusted servers](./untrusted.md)** — `untrusted "llm"`: attributes
  written from that server may be displayed but a compile error stops any
  rule, trigger, or ML block from deciding on them.
- **[`tln verify`](./verify.md)** — bounded search for `block`/`allow` verdict
  conflicts and dead rules, with a shrunk counterexample to paste into a test.
- **[Defeasible reasoning](./defeasible.md)** — `strict` rules,
  `overrides`, priority-based conflict resolution.
- **[Reactive rules](./reactive.md)** — `on change` / `on assert` /
  `on retract` blocks that fire when facts mutate.
- **[Integrity constraints](./constraints.md)** — `constraint` blocks
  with `require` / `on_violation reject|warn|quarantine`.
- **[Typed attributes](./attributes.md)** — `attribute "x" number where …` /
  `one_of [...]` declarations checked at compile time, in test fixtures and on
  `Session.Assert`.
- **[Time-travel queries](./time_travel.md)** — `was ( … ) N <unit> ago`
  detect conditions over a backend's write history (`TimeTraveler`).
- **[Classification](./classify.md)** — `classify` blocks: kNN over
  `trained_on` labeled examples, with `{class}` labels and a confidence bound.
- **[Prediction](./predict.md)** — `predict` blocks: CART decision tree over
  `trained_on` labeled examples, with a readable split path in `tln explain`.
- **[Thresholds](./thresholds.md)** — inline `learned_threshold` vs cached
  `threshold "name" { value … }` blocks, with expiry and provenance.
- **[Derived predicates](./derive.md)** — `derive p(v) { … }` blocks: named
  predicates referenced as `p(v)`, inlined to close the deductive cycle.
- **[Well-founded negation](./well-founded.md)** — negative literals in
  recursive rules, evaluated to a unique true/false/undefined model.
- **[Stratified negation](./negation.md)** — `not p(v)`: negation-as-failure
  over a derived predicate, with a signed dependency graph that rejects
  negation through recursion.

## Design notes

- [ADR-0001: ML runtime strategy](./design/0001-ml-runtime-strategy.md)
- [ADR-0003: Explainability tiers](./design/0003-explainability.md)
- [ADR-0006: classify_knn primitive](./design/0006-classify-knn.md)
- [ADR-0007: predict_decision_tree primitive](./design/0007-predict-decision-tree.md)
- [ADR-0008: ASP / stable-models as an external plugin](./design/0008-asp-plugin.md)
- [JS runtime](./js-runtime.md)

## Where the code lives

- `cmd/tln/` — CLI entry point (`build`, `test`, `run`, `explain`).
- `internal/lexer`, `internal/parser`, `internal/ast` — front end.
- `internal/validator` — pre-planning checks.
- `internal/planner` — emits `QueryPlan`s of `DatalevinQuery`,
  `MLComputation`, `GoComputation`, `Filter` steps.
- `internal/executor` — runs plans against a real `FactStore`.
- `internal/testrunner` — same dispatch against an in-memory entity
  store for `tln test` / `tln explain`.
- `internal/mlruntime` — 7 ML primitives (anomaly, learned_threshold,
  predict, forecast, cluster, classify, similar).
- `internal/optimize` — Pareto ranking, GA, ACO, ILP.
- `internal/explain` — Tier-1 Decision rendering.
- `pkg/tln/` — public Go SDK for embedding workflows.

## Reading order for new contributors

1. `examples/fleet_maintenance.tln` — every block type except combine.
2. `examples/cement_explain.tln` + the explainability ADR.
3. `examples/fleet_dispatch.tln` — Pareto ranking, simplest combine.
4. `docs/optimizers/README.md` — the optimizer family map.
5. `examples/parts_reorder.tln` (GA), `examples/parts_reorder_exact.tln`
   (ILP), `examples/service_route.tln` (ACO),
   `examples/tuned_consumption.tln` (ABC tuning, anomaly z-threshold),
   `examples/tuned_high_mileage.tln` (ABC tuning, learned percentile)
   — one example per backend.
6. `docs/optimizers/architecture.md` — code layout if you want to add
   another optimizer.
