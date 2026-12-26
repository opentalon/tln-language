package tln

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/executor"
	"github.com/opentalon/tln-language/internal/planner"
)

// FindingKind classifies a [Finding].
type FindingKind string

// Finding kinds.
const (
	// FindingConflict: one record on which a `block "T"` rule and an
	// `allow "T"` rule both fire and both verdicts survive defeasible
	// resolution.
	FindingConflict FindingKind = "conflict"
	// FindingDead: a rule that fired on no candidate record.
	FindingDead FindingKind = "dead"
)

// DefaultVerifyBudget is how many candidate records [Verify] evaluates
// per search unless [WithVerifyBudget] says otherwise.
const DefaultVerifyBudget = 4096

// verifySeed fixes the sampling order, so the same source always gives
// the same report.
const verifySeed = 1

// Finding is one issue [Verify] found.
type Finding struct {
	Kind FindingKind

	// Rules names the rules involved: the blocking rule then the allowing
	// rule for a conflict, the one rule for a dead rule.
	Rules []string

	// Target is the action both verdicts of a conflict name.
	Target string

	// Counterexample is a conflict's witness, shrunk: the facts of one
	// record (RecordID "1") on which both rules fire. Assert them into a
	// store to reproduce it, or print them with [GivenLines].
	Counterexample []Fact

	// Candidates is how many candidate records the search evaluated, and
	// Exhaustive whether that was every candidate it generated (rather
	// than a sample of them). Either way a dead rule is "no firing found",
	// not a proof that none exists.
	Candidates int
	Exhaustive bool

	// Defeated is set on a dead rule that did match candidates, but lost
	// defeasible resolution on every one of them.
	Defeated bool
}

// SkippedRule is a rule [Verify] did not search, and why — conditions a
// single record can't decide (history, timestamps, context, other records).
type SkippedRule struct {
	Rule   string
	Reason string
}

// VerifyReport is the outcome of [Verify].
type VerifyReport struct {
	Findings []Finding
	Skipped  []SkippedRule
	Checked  int // rules searched
}

// WithVerifyBudget caps how many candidate records [Verify] evaluates per
// search (default [DefaultVerifyBudget]). Candidate spaces up to the cap
// are enumerated in full; larger ones are sampled deterministically.
func WithVerifyBudget(n int) Option {
	return func(cfg *runConfig) { cfg.verifyBudget = n }
}

// Verify searches a ruleset for verdict conflicts and dead rules.
//
// For the rules under test it generates candidate records from the
// literals their conditions compare against — v-1, v, v+1 and midpoints
// for numbers, each string literal plus one that matches none, both
// booleans, and the fact being absent — and runs every candidate, one
// record in a fresh memory store, through the real engine. Nothing about
// condition semantics is reimplemented: a rule fires on a candidate when
// the engine says it does, after defeasible resolution.
//
//   - A conflict is a record on which a `block "T"` rule and an
//     `allow "T"` rule both fire. A `strict` rule or an `overrides` clause
//     that defeats one of them for that record means no conflict. The
//     witness is shrunk: facts are dropped and values simplified while the
//     conflict persists.
//   - A dead rule is one that fired (gave a verdict, an action, or — with
//     neither — matched) on no candidate. The search is bounded, so this
//     is "no firing found in N candidates", not a proof.
//
// Rules whose conditions a single record can't decide — `when`, history
// (`learned_threshold`, `is anomaly`, `correlates_with`, `was … ago`),
// timestamps, sequences, `has` over other records — are reported in
// Skipped, not as issues. Only [WithFilename] and [WithVerifyBudget]
// apply; errors are *CompileError for a source that doesn't compile.
func Verify(src string, opts ...Option) (*VerifyReport, error) {
	cfg := &runConfig{file: "<tln>", verifyBudget: DefaultVerifyBudget}
	for _, opt := range opts {
		opt(cfg)
	}
	if cfg.verifyBudget <= 0 {
		cfg.verifyBudget = DefaultVerifyBudget
	}
	prog, plans, err := compileProgram(cfg.file, src)
	if err != nil {
		return nil, err
	}

	v := &verifier{
		ctx:    context.Background(),
		prog:   prog,
		plans:  map[string]*planner.QueryPlan{},
		rules:  map[string]*ast.RuleBlock{},
		budget: cfg.verifyBudget,
		fired:  map[string]bool{},
	}
	report := &VerifyReport{}
	var supported []*ast.RuleBlock
	for _, b := range prog.Blocks {
		r, ok := b.(*ast.RuleBlock)
		if !ok {
			continue
		}
		// Every rule runs, searched or not, so one that defeats a searched
		// rule still does.
		if plan, ok := plans[r.Name]; ok {
			v.plans[r.Name] = plan
		}
		v.rules[r.Name] = r
		v.order = append(v.order, r)
		if reason := ruleSkipReason(prog, r); reason != "" {
			report.Skipped = append(report.Skipped, SkippedRule{Rule: r.Name, Reason: reason})
			continue
		}
		supported = append(supported, r)
	}
	report.Checked = len(supported)
	v.supported = map[string]bool{}
	for _, r := range supported {
		v.supported[r.Name] = true
	}

	conflicts, err := v.conflicts(supported)
	if err != nil {
		return nil, err
	}
	report.Findings = append(report.Findings, conflicts...)

	for _, r := range supported {
		if v.fired[r.Name] {
			continue
		}
		f, err := v.dead(r)
		if err != nil {
			return nil, err
		}
		if f != nil {
			report.Findings = append(report.Findings, *f)
		}
	}
	return report, nil
}

type verifier struct {
	ctx       context.Context
	prog      *ast.Program
	plans     map[string]*planner.QueryPlan // every rule's plan
	rules     map[string]*ast.RuleBlock
	order     []*ast.RuleBlock // every rule, in source order
	supported map[string]bool
	budget    int
	fired     map[string]bool // rules seen firing in any run so far
}

type verifyOutcome struct {
	fired    map[string]bool
	matched  map[string]bool
	verdicts []Verdict
}

// candidate is one record: its type and a value per domain field.
type candidate struct {
	typ  string
	vals []any
}

func (c candidate) facts(d *verifyDomain) []Fact {
	facts := []Fact{{RecordID: "1", Attribute: ":record/type", Value: c.typ}}
	for i, f := range d.fields {
		if c.vals[i] != nil {
			facts = append(facts, Fact{RecordID: "1", Attribute: f.attribute(), Value: c.vals[i]})
		}
	}
	return facts
}

// eval runs every rule over one candidate record in a fresh store.
func (v *verifier) eval(d *verifyDomain, c candidate) (*verifyOutcome, error) {
	store := NewMemoryStore()
	if err := store.Assert(v.ctx, c.facts(d)); err != nil {
		return nil, err
	}
	blocks, err := executor.NewExecutor(store).RunAll(v.ctx, v.plans)
	if err != nil {
		return nil, err
	}
	res := newResult(blocks)
	o := &verifyOutcome{fired: map[string]bool{}, matched: map[string]bool{}, verdicts: res.Verdicts}
	for name, b := range blocks {
		if len(b.Flagged) == 0 {
			continue
		}
		o.matched[name] = true
		if r := v.rules[name]; r != nil && len(r.Do) == 0 && r.Block == nil && r.Allow == nil && r.Requires == nil {
			o.fired[name] = true
		}
	}
	for _, vd := range res.Verdicts {
		o.fired[vd.Rule] = true
	}
	for _, a := range res.Actions {
		o.fired[a.Rule] = true
	}
	for name := range o.fired {
		v.fired[name] = true
	}
	return o, nil
}

// domainFor builds the candidate space over what the given rules read,
// plus what the rules on either end of their `overrides` edges read.
func (v *verifier) domainFor(rules ...*ast.RuleBlock) *verifyDomain {
	c := newShapeCollector(v.prog)
	in := map[string]bool{}
	add := func(r *ast.RuleBlock) {
		if r == nil || in[r.Name] || !v.supported[r.Name] {
			return
		}
		in[r.Name] = true
		c.rule(r)
	}
	for _, r := range rules {
		add(r)
	}
	for _, r := range rules {
		for _, o := range r.Overrides {
			add(v.rules[o])
		}
		for _, other := range v.order {
			for _, o := range other.Overrides {
				if o == r.Name {
					add(other)
				}
			}
		}
	}
	return c.domain()
}

// search evaluates candidates until pred holds: every candidate when the
// space fits the budget, else a deterministic sample of budget of them.
func (v *verifier) search(d *verifyDomain, pred func(*verifyOutcome) bool) (found *candidate, n int, exhaustive bool, err error) {
	try := func(c candidate) (bool, error) {
		n++
		o, err := v.eval(d, c)
		if err != nil {
			return false, err
		}
		return pred(o), nil
	}
	total := d.size(v.budget)
	if total <= v.budget {
		for idx := 0; idx < total; idx++ {
			c := d.decode(idx)
			if ok, err := try(c); err != nil || ok {
				return &c, n, true, err
			}
		}
		return nil, n, true, nil
	}
	rng := rand.New(rand.NewSource(verifySeed))
	seen := map[string]bool{}
	for attempts := 0; n < v.budget && attempts < v.budget*8; attempts++ {
		c := candidate{typ: d.types[rng.Intn(len(d.types))], vals: make([]any, len(d.fields))}
		for i, vs := range d.values {
			c.vals[i] = vs[rng.Intn(len(vs))]
		}
		key := fmt.Sprintf("%q%v", c.typ, c.vals)
		if seen[key] {
			continue
		}
		seen[key] = true
		if ok, err := try(c); err != nil || ok {
			return &c, n, false, err
		}
	}
	return nil, n, false, nil
}

// decode maps an index to a candidate, first field varying fastest, so
// index 0 is the record with every fact absent.
func (d *verifyDomain) decode(idx int) candidate {
	c := candidate{vals: make([]any, len(d.fields))}
	for i, vs := range d.values {
		c.vals[i] = vs[idx%len(vs)]
		idx /= len(vs)
	}
	c.typ = d.types[idx%len(d.types)]
	return c
}

func (v *verifier) conflicts(rules []*ast.RuleBlock) ([]Finding, error) {
	var out []Finding
	for _, b := range rules {
		if b.Block == nil || *b.Block == "" {
			continue // a bare `block` names nothing an allow could
		}
		target := *b.Block
		for _, a := range rules {
			if a.Allow == nil || *a.Allow != target {
				continue
			}
			pred := func(o *verifyOutcome) bool {
				return hasVerdict(o.verdicts, b.Name, VerdictBlock, target) &&
					hasVerdict(o.verdicts, a.Name, VerdictAllow, target)
			}
			d := v.domainFor(b, a)
			c, n, exhaustive, err := v.search(d, pred)
			if err != nil {
				return nil, err
			}
			if c == nil {
				continue
			}
			shrunk, err := v.shrink(d, *c, pred)
			if err != nil {
				return nil, err
			}
			out = append(out, Finding{
				Kind: FindingConflict, Rules: []string{b.Name, a.Name}, Target: target,
				Counterexample: shrunk.facts(d), Candidates: n, Exhaustive: exhaustive,
			})
		}
	}
	return out, nil
}

func (v *verifier) dead(r *ast.RuleBlock) (*Finding, error) {
	matched := false
	pred := func(o *verifyOutcome) bool {
		matched = matched || o.matched[r.Name]
		return o.fired[r.Name]
	}
	c, n, exhaustive, err := v.search(v.domainFor(r), pred)
	if err != nil || c != nil {
		return nil, err
	}
	return &Finding{
		Kind: FindingDead, Rules: []string{r.Name},
		Candidates: n, Exhaustive: exhaustive, Defeated: matched,
	}, nil
}

func hasVerdict(vs []Verdict, rule, kind, target string) bool {
	for _, v := range vs {
		if v.EntityID == 1 && v.Rule == rule && v.Kind == kind && v.Target == target {
			return true
		}
	}
	return false
}

// shrink greedily simplifies a witness while pred still holds: each fact
// is first dropped, else moved to the simplest value that keeps it.
func (v *verifier) shrink(d *verifyDomain, c candidate, pred func(*verifyOutcome) bool) (candidate, error) {
	cur := candidate{typ: c.typ, vals: append([]any(nil), c.vals...)}
	order := make([][]any, len(d.values))
	for i, vs := range d.values {
		order[i] = simplestFirst(vs)
	}
	for changed := true; changed; {
		changed = false
		for i := range cur.vals {
			for _, cand := range order[i] {
				if cand == cur.vals[i] {
					break // only ever move to something simpler
				}
				next := candidate{typ: cur.typ, vals: append([]any(nil), cur.vals...)}
				next.vals[i] = cand
				o, err := v.eval(d, next)
				if err != nil {
					return cur, err
				}
				if pred(o) {
					cur, changed = next, true
					break
				}
			}
		}
	}
	return cur, nil
}

// simplestFirst orders candidate values: absent, booleans, numbers by
// magnitude, then strings as the conditions name them.
func simplestFirst(vs []any) []any {
	out := append([]any(nil), vs...)
	rank := func(x any) (int, float64) {
		switch xv := x.(type) {
		case nil:
			return 0, 0
		case bool:
			if xv {
				return 1, 1
			}
			return 1, 0
		case float64:
			// 0, 1, -1, 2, -2, …: smaller magnitude first, positive first.
			k := math.Abs(xv) * 2
			if xv < 0 {
				k++
			}
			return 2, k
		}
		return 3, 0
	}
	sort.SliceStable(out, func(i, j int) bool {
		ci, ki := rank(out[i])
		cj, kj := rank(out[j])
		if ci != cj {
			return ci < cj
		}
		return ki < kj
	})
	return out
}

// GivenLines renders facts as the body of a .tln.test `given { … }`
// block, one record per `record` line followed by its `attr` lines, so a
// [Finding] counterexample can be pasted straight into a test.
func GivenLines(facts []Fact) []string {
	var ids []string
	byID := map[string][]Fact{}
	for _, f := range facts {
		if _, ok := byID[f.RecordID]; !ok {
			ids = append(ids, f.RecordID)
		}
		byID[f.RecordID] = append(byID[f.RecordID], f)
	}
	var lines []string
	for _, id := range ids {
		rec := "record " + id
		var attrs []string
		for _, f := range byID[id] {
			switch {
			case f.Attribute == ":record/type":
				rec += " type " + formatGivenValue(f.Value)
			case strings.HasPrefix(f.Attribute, ":record/"):
				rec += " " + strings.TrimPrefix(f.Attribute, ":record/") + " " + formatGivenValue(f.Value)
			default:
				attrs = append(attrs, fmt.Sprintf("attr %s %s %s", id,
					strconv.Quote(strings.TrimPrefix(f.Attribute, ":attr/")), formatGivenValue(f.Value)))
			}
		}
		lines = append(lines, rec)
		lines = append(lines, attrs...)
	}
	return lines
}

func formatGivenValue(v any) string {
	switch vv := v.(type) {
	case string:
		return strconv.Quote(vv)
	case float64:
		return strconv.FormatFloat(vv, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(vv)
	case []any:
		parts := make([]string, len(vv))
		for i, e := range vv {
			parts[i] = formatGivenValue(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprintf("%v", v)
}
