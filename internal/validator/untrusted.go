package validator

import (
	"fmt"
	"sort"
	"strings"

	"github.com/opentalon/tln-language/internal/ast"
)

// ─── untrusted servers (taint check) ──────────────────────────────────────────
//
// `untrusted "llm"` marks a tool server whose output may be shown but never
// acted on: "the LLM talks, it can't decide". Every attribute an `enrich`
// writes from an untrusted server is tainted, and taint propagates — an enrich
// whose selector or tool arguments read a tainted attribute writes tainted
// attributes too (computed to a fixed point). A *decision* that reads a
// tainted attribute is a compile error:
//
//   - selectors / `when` / `having` / `require` / calculate `where` of rule,
//     detect, recommend, combine, constraint, predict, forecast, cluster,
//     classify, decide, find similar / find related, state_machine
//     (guards, invariants, state_attr), workflow step `when`, and the
//     `if` / `while` / `for each` control flow of a `remediate` body;
//   - everything those blocks compute a verdict from: ML `features`,
//     `trained_on`, `label_attr`, decide `ask`, cluster `by`, similar/related
//     `to`/`seeds`, forecast `series`, combine objectives / constraints /
//     coordinates, calculate `of`, detect `pattern ... by`, rule `every ... on`,
//     and `model` features;
//   - `on change attr X` triggers (and their `to` value and `when`).
//
// `is "define"` and derived-predicate references are followed, so laundering a
// tainted read through a define or derive does not hide it.
//
// *Display* uses stay legal: label / reason / suggest templates, `do` action
// arguments, `return` columns, logger messages, and tool arguments (an enrich
// reading a tainted attribute only propagates the taint).

// taintOrigin records why an attribute is tainted: the untrusted server it
// ultimately came from, the enrich that wrote it, and — when the enrich only
// read a tainted attribute rather than calling the untrusted server itself —
// the attribute it was propagated from.
type taintOrigin struct {
	server string
	enrich string
	from   string
}

// taintRead is one decision read of an attribute; via names the define /
// derive the read was reached through ("" when it is in the block itself).
type taintRead struct {
	attr string
	via  string
}

type taintWalker struct {
	defines map[string]*ast.DefineBlock
	derives map[string]*ast.DeriveBlock
}

func (v *validator) checkUntrusted() {
	untrusted := map[string]bool{}
	for _, b := range v.prog.Blocks {
		u, ok := b.(*ast.UntrustedBlock)
		if !ok {
			continue
		}
		if strings.TrimSpace(u.Server) == "" {
			v.errAt(u.Pos, "untrusted requires a non-empty server name", `e.g. untrusted "llm"`)
			continue
		}
		if untrusted[u.Server] {
			v.warnAt(u.Pos, fmt.Sprintf("server %q is already declared untrusted", u.Server), "remove the duplicate declaration")
		}
		untrusted[u.Server] = true
	}
	if len(untrusted) == 0 {
		return
	}

	blocks := flattenModules(v.prog.Blocks)
	w := &taintWalker{defines: map[string]*ast.DefineBlock{}, derives: map[string]*ast.DeriveBlock{}}
	for _, b := range blocks {
		switch bb := b.(type) {
		case *ast.DefineBlock:
			w.defines[bb.Name] = bb
		case *ast.DeriveBlock:
			w.derives[bb.Name] = bb
		}
	}

	taint := w.taintedAttrs(blocks, untrusted)
	if len(taint) == 0 {
		return
	}

	for _, b := range blocks {
		reads := w.decisionReads(b)
		reported := map[string]bool{}
		for _, r := range reads {
			o, ok := taint[r.attr]
			if !ok || reported[r.attr] {
				continue
			}
			reported[r.attr] = true
			v.errAt(blockPos(b),
				fmt.Sprintf("%s reads %s, written from untrusted server %q", blockLabel(b), r.attr, o.server),
				taintHint(r, taint))
		}
	}
}

// taintedAttrs computes the tainted attribute set to a fixed point: direct
// writes of enriches calling an untrusted server, then writes of any enrich
// whose selector or tool arguments read an already-tainted attribute.
func (w *taintWalker) taintedAttrs(blocks []ast.Block, untrusted map[string]bool) map[string]taintOrigin {
	var enriches []*ast.EnrichBlock
	for _, b := range blocks {
		if e, ok := b.(*ast.EnrichBlock); ok {
			enriches = append(enriches, e)
		}
	}
	taint := map[string]taintOrigin{}
	mark := func(e *ast.EnrichBlock, o taintOrigin) bool {
		changed := false
		for _, u := range e.Updates {
			if _, ok := taint[u.Attr]; !ok && u.Attr != "" {
				taint[u.Attr] = o
				changed = true
			}
		}
		return changed
	}
	// Direct writes first, so an attribute written straight from an untrusted
	// server is reported as such even when a propagation path also reaches it.
	for _, e := range enriches {
		if e.Call != nil && untrusted[e.Call.Server] {
			mark(e, taintOrigin{server: e.Call.Server, enrich: e.Name})
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range enriches {
			for _, r := range w.enrichReads(e) {
				if o, ok := taint[r.attr]; ok {
					if mark(e, taintOrigin{server: o.server, enrich: e.Name, from: r.attr}) {
						changed = true
					}
					break
				}
			}
		}
	}
	return taint
}

// enrichReads is every attribute an enrich consults: its selector and its tool
// arguments. Arguments are walked in sorted key order for stable diagnostics.
func (w *taintWalker) enrichReads(e *ast.EnrichBlock) []taintRead {
	var out []taintRead
	add := func(attr, via string) { out = append(out, taintRead{attr, via}) }
	w.selector(e.Selector, add)
	if e.Call != nil {
		w.callArgs(e.Call, add)
	}
	return out
}

func (w *taintWalker) callArgs(c *ast.MCPCall, add func(attr, via string)) {
	keys := make([]string, 0, len(c.Args))
	for k := range c.Args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w.expr(c.Args[k], "", add)
	}
}

// decisionReads lists the attributes a block decides on — see the file
// comment for the decision / display split. Blocks that only talk (enrich,
// collect, connector) or are inlined at their use sites (define, derive)
// contribute nothing here.
func (w *taintWalker) decisionReads(b ast.Block) []taintRead {
	var out []taintRead
	add := func(attr, via string) { out = append(out, taintRead{attr, via}) }
	cond := func(c ast.Condition) { w.cond(c, "", map[string]bool{}, add) }
	conds := func(cs []ast.Condition) {
		for _, c := range cs {
			cond(c)
		}
	}
	expr := func(e ast.Expr) { w.expr(e, "", add) }
	exprs := func(es []ast.Expr) {
		for _, e := range es {
			expr(e)
		}
	}
	attr := func(name string) {
		if name != "" {
			add(name, "")
		}
	}
	trained := func(t *ast.TrainedOnClause) {
		if t != nil {
			conds(t.Conditions)
		}
	}
	calcs := func(cs []ast.CalculateClause) {
		for _, c := range cs {
			expr(c.Value)
			conds(c.Where)
		}
	}
	remediate := func(r *ast.RemediateClause) {
		if r != nil {
			w.actions(r.Body, add)
		}
	}
	recommend := func(r *ast.RecommendBlock) {
		if r == nil {
			return
		}
		cond(r.When)
		calcs(r.Calculate)
		remediate(r.Remediate)
	}

	switch bb := b.(type) {
	case *ast.RuleBlock:
		if bb.Selector != nil {
			w.selector(*bb.Selector, add)
		}
		cond(bb.When)
		if bb.Every != nil {
			attr(bb.Every.OnAttr)
		}
	case *ast.DetectBlock:
		w.selector(bb.Selector, add)
		if bb.Pattern != nil {
			attr(bb.Pattern.GroupBy)
		}
		calcs(bb.Calculate)
		conds(bb.Having)
		if bb.Predict != nil {
			exprs(bb.Predict.Features)
			trained(bb.Predict.TrainedOn)
		}
		if bb.Forecast != nil {
			expr(bb.Forecast.Series.Attr)
			if bb.Forecast.Predict != nil {
				cond(bb.Forecast.Predict.Condition)
			}
		}
		if bb.Cluster != nil {
			exprs(bb.Cluster.ByAttrs)
		}
		if bb.Similar != nil {
			expr(bb.Similar.To)
		}
		if bb.Related != nil {
			expr(bb.Related.To)
			exprs(bb.Related.Seeds)
		}
		recommend(bb.Recommend)
		remediate(bb.Remediate)
	case *ast.RecommendBlock:
		recommend(bb)
	case *ast.CombineBlock:
		w.selector(bb.Selector, add)
		for _, o := range bb.Optimize {
			expr(o.Attr)
		}
		for _, c := range bb.Constraints {
			expr(c.Left)
			expr(c.Right)
		}
		if bb.Coordinates != nil {
			expr(bb.Coordinates.X)
			expr(bb.Coordinates.Y)
		}
	case *ast.ConstraintBlock:
		w.selector(bb.Selector, add)
		cond(bb.Require)
	case *ast.PredictBlock:
		w.selector(bb.Selector, add)
		exprs(bb.Features)
		trained(bb.TrainedOn)
		attr(bb.LabelAttr)
	case *ast.ClassifyBlock:
		w.selector(bb.Selector, add)
		exprs(bb.Features)
		trained(bb.TrainedOn)
		attr(bb.LabelAttr)
	case *ast.DecideBlock:
		w.selector(bb.Selector, add)
		exprs(bb.Features)
		trained(bb.TrainedOn)
		attr(bb.LabelAttr)
		expr(bb.Ask)
	case *ast.ForecastBlock:
		w.selector(bb.Selector, add)
		expr(bb.Series.Attr)
		if bb.Predict != nil {
			cond(bb.Predict.Condition)
		}
		cond(bb.When)
	case *ast.ClusterBlock:
		w.selector(bb.Selector, add)
		exprs(bb.ByAttrs)
	case *ast.SimilarBlock:
		w.selector(bb.Selector, add)
		expr(bb.To)
	case *ast.RelatedBlock:
		w.selector(bb.Selector, add)
		expr(bb.To)
		exprs(bb.Seeds)
	case *ast.OnBlock:
		if bb.Trigger == "change" {
			attr(bb.Attr)
		}
		expr(bb.ToValue)
		cond(bb.When)
	case *ast.StateMachineBlock:
		w.selector(bb.Selector, add)
		attr(bb.StateAttr)
		for _, t := range bb.Transitions {
			cond(t.When)
		}
		for _, inv := range bb.Invariants {
			cond(inv.Required)
		}
	case *ast.WorkflowBlock:
		for _, s := range bb.Steps {
			cond(s.When)
		}
	case *ast.ModelBlock:
		exprs(bb.Features)
	}
	return out
}

// actions walks a remediate body: branch / loop conditions and `for each`
// sources decide which calls happen; the tool arguments themselves only talk.
func (w *taintWalker) actions(as []ast.Action, add func(attr, via string)) {
	for _, a := range as {
		switch aa := a.(type) {
		case *ast.IfAction:
			w.cond(aa.Cond, "", map[string]bool{}, add)
			w.actions(aa.Then, add)
			w.actions(aa.Else, add)
		case *ast.WhileAction:
			w.cond(aa.Cond, "", map[string]bool{}, add)
			w.actions(aa.Body, add)
		case *ast.ForEachAction:
			w.expr(aa.Over, "", add)
			w.actions(aa.Body, add)
		}
	}
}

func (w *taintWalker) selector(s ast.Selector, add func(attr, via string)) {
	for _, c := range s.Conditions {
		w.cond(c, "", map[string]bool{}, add)
	}
}

// cond reports every attribute a condition reads, following `is "define"` and
// derived-predicate references (seen breaks reference cycles, which the
// validator reports separately).
func (w *taintWalker) cond(c ast.Condition, via string, seen map[string]bool, add func(attr, via string)) {
	switch cc := c.(type) {
	case nil:
	case *ast.LogicalCondition:
		w.cond(cc.Left, via, seen, add)
		w.cond(cc.Right, via, seen, add)
	case *ast.NotCondition:
		w.cond(cc.Inner, via, seen, add)
	case *ast.AsOfCondition:
		w.cond(cc.Inner, via, seen, add)
	case *ast.CompareCondition:
		w.expr(cc.Left, via, add)
		w.expr(cc.Right, via, add)
	case *ast.MembershipCondition:
		w.expr(cc.Expr, via, add)
		for _, m := range cc.Members {
			w.expr(m, via, add)
		}
	case *ast.StringMatchCondition:
		w.expr(cc.Subject, via, add)
	case *ast.HasCondition:
		w.expr(cc.Subject, via, add)
		if cc.Type != "" {
			add(cc.Type, via)
		}
	case *ast.TemporalCondition:
		w.expr(cc.Subject, via, add)
	case *ast.ChangedToCondition:
		add(cc.Attribute, via)
		w.expr(cc.Value, via, add)
	case *ast.AnomalyCondition:
		w.expr(cc.Subject, via, add)
	case *ast.CorrelationCondition:
		w.expr(cc.Left, via, add)
		w.expr(cc.Right, via, add)
	case *ast.RecordSequenceCondition:
		if cc.On != "" {
			add(cc.On, via)
		}
	case *ast.IsCondition:
		w.expr(cc.Subject, via, add)
		key := "define:" + cc.Name
		def, ok := w.defines[cc.Name]
		if !ok || seen[key] {
			return
		}
		seen[key] = true
		inner := chainVia(via, fmt.Sprintf("define %q", cc.Name))
		for _, dc := range def.Conditions {
			w.cond(dc, inner, seen, add)
		}
		if def.ForEach != nil {
			w.expr(def.ForEach.Over, inner, add)
			for _, dc := range def.ForEach.Body {
				w.cond(dc, inner, seen, add)
			}
		}
	case *ast.PredicateCallCondition:
		key := "derive:" + cc.Name
		d, ok := w.derives[cc.Name]
		if !ok || seen[key] {
			return
		}
		seen[key] = true
		inner := chainVia(via, fmt.Sprintf("derive %s", cc.Name))
		for _, dc := range d.Selector.Conditions {
			w.cond(dc, inner, seen, add)
		}
	}
}

// expr reports every attribute an expression reads. Bare identifiers count:
// `type == "day"` reads the record's type attribute.
func (w *taintWalker) expr(e ast.Expr, via string, add func(attr, via string)) {
	switch ee := e.(type) {
	case *ast.AttrExpr:
		add(ee.Name, via)
	case *ast.IdentExpr:
		add(ee.Name, via)
	case *ast.BinaryExpr:
		w.expr(ee.Left, via, add)
		w.expr(ee.Right, via, add)
	case *ast.UnaryExpr:
		w.expr(ee.Operand, via, add)
	case *ast.ListExpr:
		for _, el := range ee.Elements {
			w.expr(el, via, add)
		}
	case *ast.CallExpr:
		for _, a := range ee.Args {
			w.expr(a, via, add)
		}
	case *ast.AggregateExpr:
		w.expr(ee.Arg, via, add)
	case *ast.LearnedThresholdExpr:
		w.expr(ee.Subject, via, add)
	case *ast.MapExpr:
		w.expr(ee.Source, via, add)
	case *ast.FindExpr:
		// The predicate reads the element's fields, not record attributes.
		w.expr(ee.Source, via, add)
	}
}

func chainVia(outer, inner string) string {
	if outer == "" {
		return inner
	}
	return outer + " → " + inner
}

// taintHint explains the path: the define/derive the read went through, and
// how the attribute came to be tainted (direct write or propagation chain).
func taintHint(r taintRead, taint map[string]taintOrigin) string {
	var parts []string
	if r.via != "" {
		parts = append(parts, "read via "+r.via)
	}
	attr, steps := r.attr, []string{}
	seen := map[string]bool{}
	for !seen[attr] {
		seen[attr] = true
		o := taint[attr]
		if o.from == "" {
			steps = append(steps, fmt.Sprintf("%s ← enrich %q (tool %q)", attr, o.enrich, o.server))
			break
		}
		steps = append(steps, fmt.Sprintf("%s ← enrich %q", attr, o.enrich))
		attr = o.from
	}
	parts = append(parts, "taint: "+strings.Join(steps, " ← "))
	parts = append(parts, "untrusted output may only be displayed (templates, do arguments), not decided on")
	return strings.Join(parts, "; ")
}

// blockLabel names a block the way diagnostics refer to it: `rule "Bad"`.
// Reactive blocks already carry a descriptive synthesized name.
func blockLabel(b ast.Block) string {
	kind := ""
	switch b.(type) {
	case *ast.RuleBlock:
		kind = "rule"
	case *ast.DetectBlock:
		kind = "detect"
	case *ast.RecommendBlock:
		kind = "recommend"
	case *ast.CombineBlock:
		kind = "combine"
	case *ast.ConstraintBlock:
		kind = "constraint"
	case *ast.PredictBlock:
		kind = "predict"
	case *ast.ClassifyBlock:
		kind = "classify"
	case *ast.DecideBlock:
		kind = "decide"
	case *ast.ForecastBlock:
		kind = "forecast"
	case *ast.ClusterBlock:
		kind = "cluster"
	case *ast.SimilarBlock:
		kind = "find similar"
	case *ast.RelatedBlock:
		kind = "find related"
	case *ast.StateMachineBlock:
		kind = "state_machine"
	case *ast.WorkflowBlock:
		kind = "workflow"
	case *ast.ModelBlock:
		kind = "model"
	case *ast.OnBlock:
		return b.BlockName()
	default:
		return fmt.Sprintf("%q", b.BlockName())
	}
	return fmt.Sprintf("%s %q", kind, b.BlockName())
}

// flattenModules returns blocks with every `module` replaced by its members,
// so the taint check sees enriches and decisions declared inside a module.
func flattenModules(blocks []ast.Block) []ast.Block {
	out := make([]ast.Block, 0, len(blocks))
	for _, b := range blocks {
		if m, ok := b.(*ast.ModuleBlock); ok {
			out = append(out, flattenModules(m.Members)...)
			continue
		}
		out = append(out, b)
	}
	return out
}
