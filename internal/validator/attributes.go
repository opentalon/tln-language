package validator

import (
	"fmt"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/attrtypes"
	"github.com/opentalon/tln-language/internal/constraints"
	"github.com/opentalon/tln-language/internal/gen"
)

// ─── Typed attribute declarations ─────────────────────────────────────────────

// checkAttributes validates `attribute "name" TYPE [where ...]` declarations
// and every condition that reads a declared attribute, as `attr "x"` or as
// a bare identifier. Conditions over undeclared attributes are untouched, so
// a program without declarations validates exactly as before. Only
// conditions are checked — `do` arguments and `reason` templates are not.
// Declarations and blocks inside a `module` are included. See
// docs/attributes.md.
func (v *validator) checkAttributes() {
	schema := attrtypes.Schema{}
	for _, d := range attrtypes.Decls(v.prog.Blocks) {
		if prev, dup := schema[d.Name]; dup {
			v.errAt(d.Pos, fmt.Sprintf("attribute %q is declared more than once (first declared at line %d)", d.Name, prev.Pos.Line),
				"keep a single declaration per attribute")
			continue
		}
		schema[d.Name] = d
		v.checkRefinement(d)
	}
	if len(schema) == 0 {
		return
	}
	for _, b := range flattenModules(v.prog.Blocks) {
		pos := blockPos(b)
		ctx := fmt.Sprintf("in %q", b.BlockName())
		bound := boundNames(b)
		ref := func(e ast.Expr) *ast.AttributeDecl {
			switch ee := e.(type) {
			case *ast.AttrExpr:
				return schema[ee.Name]
			case *ast.IdentExpr:
				// A bare identifier reads the attribute of that name
				// unless the block binds the name itself.
				if !bound[ee.Name] {
					return schema[ee.Name]
				}
			}
			return nil
		}
		walkTypedConditions(b, func(c ast.Condition) {
			v.checkTypedCondition(pos, ctx, c, ref)
		})
		// `on change attr "x" to <literal>` can never fire on a value the
		// declaration rules out.
		if on, ok := b.(*ast.OnBlock); ok && on.ToValue != nil {
			if d := schema[on.Attr]; d != nil {
				if val, ok := staticValue(on.ToValue); ok {
					if err := attrtypes.CheckStatic(d, val); err != nil {
						v.errAt(on.Pos, fmt.Sprintf("%s: the change target can never occur: %v", ctx, err), "")
					}
				}
			}
		}
	}
}

// checkRefinement validates a declaration's `where` clause: it is allowed on
// number, string and date only; it is limited to comparisons, membership and
// and/or/not over `self` and literals; its literals must match the declared
// type; and its numeric bounds must leave at least one value.
func (v *validator) checkRefinement(d *ast.AttributeDecl) {
	if d.Type == ast.AttrTypeOneOf && len(d.OneOf) == 0 {
		v.errAt(d.Pos, fmt.Sprintf("attribute %q: one_of needs at least one value", d.Name), "")
	}
	if d.Where == nil {
		return
	}
	ctx := fmt.Sprintf("attribute %q refinement", d.Name)
	switch d.Type {
	case ast.AttrTypeNumber, ast.AttrTypeString, ast.AttrTypeDate:
	default:
		v.errAt(d.Pos, fmt.Sprintf("%s: `where` is only allowed on number, string and date attributes, not %s", ctx, d.Type),
			"one_of already lists every allowed value")
		return
	}
	shapeOK := true
	walkCond(d.Where, func(c ast.Condition) {
		var exprs []ast.Expr
		switch cc := c.(type) {
		case *ast.LogicalCondition, *ast.NotCondition:
			return
		case *ast.CompareCondition:
			exprs = []ast.Expr{cc.Left, cc.Right}
		case *ast.MembershipCondition:
			exprs = append([]ast.Expr{cc.Expr}, cc.Members...)
		default:
			shapeOK = false
			v.errAt(d.Pos, fmt.Sprintf("%s: only comparisons, `in [...]` and and/or/not are allowed, got `%s`", ctx, gen.Condition(c)), "")
			return
		}
		for _, e := range exprs {
			if !refinementExpr(e) {
				shapeOK = false
				v.errAt(d.Pos, fmt.Sprintf("%s: `%s` may only reference `self` and literals", ctx, gen.Condition(c)),
					"a refinement constrains the attribute's own value")
				return
			}
		}
	})
	if !shapeOK {
		return
	}
	// A call the evaluator does not know would make every later check of
	// the attribute fail, so reject it here.
	callsOK := true
	walkCond(d.Where, func(c ast.Condition) {
		var exprs []ast.Expr
		switch cc := c.(type) {
		case *ast.CompareCondition:
			exprs = []ast.Expr{cc.Left, cc.Right}
		case *ast.MembershipCondition:
			exprs = append([]ast.Expr{cc.Expr}, cc.Members...)
		}
		for _, e := range exprs {
			walkCalls(e, func(call *ast.CallExpr) {
				if err := constraints.CheckCall(call.Func, len(call.Args)); err != nil {
					callsOK = false
					v.errAt(d.Pos, fmt.Sprintf("%s: %v", ctx, err), "")
				}
			})
		}
	})
	if !callsOK {
		return
	}
	// Type-check the refinement's literals by treating `self` as a reference
	// to the bare declared type (no refinement — that is what's being built).
	base := &ast.AttributeDecl{Name: d.Name, Type: d.Type}
	selfRef := func(e ast.Expr) *ast.AttributeDecl {
		if id, ok := e.(*ast.IdentExpr); ok && id.Name == attrtypes.SelfName {
			return base
		}
		return nil
	}
	walkCond(d.Where, func(c ast.Condition) {
		v.checkTypedCondition(d.Pos, ctx, c, selfRef)
	})
	if r, ok := attrtypes.Range(d); ok && r.Empty() {
		v.errAt(d.Pos, fmt.Sprintf("%s: `%s` admits no value", ctx, gen.Condition(d.Where)), "")
	}
}

// refinementExpr reports whether e uses only `self`, literals, `today`,
// arithmetic and builtin calls — no attribute or context reads.
func refinementExpr(e ast.Expr) bool {
	switch ee := e.(type) {
	case *ast.IdentExpr:
		return ee.Name == attrtypes.SelfName
	case *ast.LiteralExpr, *ast.TodayExpr:
		return true
	case *ast.UnaryExpr:
		return refinementExpr(ee.Operand)
	case *ast.BinaryExpr:
		return refinementExpr(ee.Left) && refinementExpr(ee.Right)
	case *ast.CallExpr:
		for _, a := range ee.Args {
			if !refinementExpr(a) {
				return false
			}
		}
		return true
	}
	return false
}

// checkTypedCondition checks one atomic condition against the declarations
// ref resolves. ctx prefixes each message ("in \"rule name\"").
func (v *validator) checkTypedCondition(pos ast.Pos, ctx string, c ast.Condition, ref func(ast.Expr) *ast.AttributeDecl) {
	switch cc := c.(type) {
	case *ast.CompareCondition:
		ld, rd := ref(cc.Left), ref(cc.Right)
		switch {
		case ld != nil && rd != nil:
			lk, rk := attrtypes.Kind(ld), attrtypes.Kind(rd)
			if lk != "" && rk != "" && lk != rk {
				v.errAt(pos, fmt.Sprintf("%s: `%s` compares incompatible types: %s; %s", ctx, gen.Condition(c),
					attrtypes.Describe(ld), attrtypes.Describe(rd)), "")
			}
		case ld != nil:
			v.checkAgainst(pos, ctx, c, ld, cc.Op, cc.Right)
		case rd != nil:
			v.checkAgainst(pos, ctx, c, rd, attrtypes.Flip(cc.Op), cc.Left)
		}
	case *ast.MembershipCondition:
		d := ref(cc.Expr)
		if d == nil {
			return
		}
		for _, m := range cc.Members {
			val, ok := staticValue(m)
			if !ok {
				continue
			}
			if err := attrtypes.CheckStatic(d, val); err != nil {
				v.errAt(pos, fmt.Sprintf("%s: `%s` lists a value the attribute can never hold: %v", ctx, gen.Condition(c), err), "")
			}
		}
	case *ast.StringMatchCondition:
		d := ref(cc.Subject)
		if d == nil {
			return
		}
		if k := attrtypes.Kind(d); k != "" && k != ast.AttrTypeString {
			v.errAt(pos, fmt.Sprintf("%s: `%s` applies a string match to a non-string attribute: %s", ctx, gen.Condition(c), attrtypes.Describe(d)), "")
		}
	}
}

// checkAgainst checks `<typed attr> op other`, where other is not itself a
// typed attribute.
func (v *validator) checkAgainst(pos ast.Pos, ctx string, c ast.Condition, d *ast.AttributeDecl, op string, other ast.Expr) {
	kind := attrtypes.Kind(d)
	if isDateExpr(other) {
		if kind != "" && kind != ast.AttrTypeDate {
			v.errAt(pos, fmt.Sprintf("%s: `%s` compares with a date, but %s", ctx, gen.Condition(c), attrtypes.Describe(d)), "")
		}
		return
	}
	val, ok := staticValue(other)
	if !ok {
		return
	}
	switch op {
	case "==", "!=":
		if err := attrtypes.CheckStatic(d, val); err != nil {
			verdict := "can never be true"
			if op == "!=" {
				verdict = "is always true"
			}
			v.errAt(pos, fmt.Sprintf("%s: `%s` %s: %v", ctx, gen.Condition(c), verdict, err), "")
		}
		return
	}
	if err := attrtypes.TypeError(d, val); err != nil {
		v.errAt(pos, fmt.Sprintf("%s: `%s` compares with a value of the wrong type: %v", ctx, gen.Condition(c), err), "")
		return
	}
	if kind == ast.AttrTypeBool {
		v.errAt(pos, fmt.Sprintf("%s: `%s` orders a bool attribute: %s", ctx, gen.Condition(c), attrtypes.Describe(d)),
			"use == or != for bool attributes")
		return
	}
	lit, isNum := attrtypes.NumberLiteral(other)
	if !isNum {
		return
	}
	bound, ok := attrtypes.Bound(op, lit)
	if !ok {
		return
	}
	switch d.Type {
	case ast.AttrTypeNumber:
		if r, ok := attrtypes.Range(d); ok && r.Intersect(bound).Empty() {
			v.errAt(pos, fmt.Sprintf("%s: `%s` can never be true: %s, so %q is %s", ctx, gen.Condition(c),
				attrtypes.Describe(d), d.Name, r), "")
		}
	case ast.AttrTypeOneOf:
		for _, m := range d.OneOf {
			if f, ok := attrtypes.NumberLiteral(&ast.LiteralExpr{Value: m}); ok && !bound.Intersect(attrtypes.Interval{Lo: f, Hi: f}).Empty() {
				return
			}
		}
		v.errAt(pos, fmt.Sprintf("%s: `%s` can never be true: no value of %s satisfies it", ctx, gen.Condition(c), attrtypes.Describe(d)), "")
	}
}

// staticValue returns the value of a compile-time literal: a string, number
// or bool literal, or a negated number.
func staticValue(e ast.Expr) (any, bool) {
	if f, ok := attrtypes.NumberLiteral(e); ok {
		return f, true
	}
	lit, ok := e.(*ast.LiteralExpr)
	if !ok {
		return nil, false
	}
	switch lit.Value.(type) {
	case string, bool:
		return lit.Value, true
	}
	return nil, false
}

// isDateExpr reports whether e is a date-valued expression: `today`,
// `today ± N units`, `now()` or `date(...)`.
func isDateExpr(e ast.Expr) bool {
	switch ee := e.(type) {
	case *ast.TodayExpr:
		return true
	case *ast.BinaryExpr:
		return isDateExpr(ee.Left)
	case *ast.CallExpr:
		return ee.Func == "date" || ee.Func == "now"
	}
	return false
}

// walkCalls visits every function call in e.
func walkCalls(e ast.Expr, fn func(*ast.CallExpr)) {
	switch ee := e.(type) {
	case *ast.UnaryExpr:
		walkCalls(ee.Operand, fn)
	case *ast.BinaryExpr:
		walkCalls(ee.Left, fn)
		walkCalls(ee.Right, fn)
	case *ast.CallExpr:
		fn(ee)
		for _, a := range ee.Args {
			walkCalls(a, fn)
		}
	}
}

// boundNames returns the identifiers a block binds itself — `self`,
// calculate results and for-each variables — which a bare identifier in
// its conditions refers to instead of an attribute.
func boundNames(b ast.Block) map[string]bool {
	out := map[string]bool{attrtypes.SelfName: true}
	var calcs []ast.CalculateClause
	var rem *ast.RemediateClause
	switch bb := b.(type) {
	case *ast.DetectBlock:
		calcs, rem = bb.Calculate, bb.Remediate
		if bb.Recommend != nil {
			calcs = append(calcs, bb.Recommend.Calculate...)
		}
	case *ast.RecommendBlock:
		calcs, rem = bb.Calculate, bb.Remediate
	}
	for _, c := range calcs {
		out[c.Name] = true
	}
	if rem != nil {
		walkActions(rem.Body, func(a ast.Action) {
			if fe, ok := a.(*ast.ForEachAction); ok {
				out[fe.Variable] = true
			}
		})
	}
	return out
}

// walkActions visits every action in body, descending into if / for-each /
// while bodies.
func walkActions(body []ast.Action, fn func(ast.Action)) {
	for _, a := range body {
		fn(a)
		switch aa := a.(type) {
		case *ast.IfAction:
			walkActions(aa.Then, fn)
			walkActions(aa.Else, fn)
		case *ast.ForEachAction:
			walkActions(aa.Body, fn)
		case *ast.WhileAction:
			walkActions(aa.Body, fn)
		}
	}
}

// walkRemediate visits the if / while conditions of a remediate body.
func walkRemediate(rem *ast.RemediateClause, fn func(ast.Condition)) {
	if rem == nil {
		return
	}
	walkActions(rem.Body, func(a ast.Action) {
		switch aa := a.(type) {
		case *ast.IfAction:
			walkCond(aa.Cond, fn)
		case *ast.WhileAction:
			walkCond(aa.Cond, fn)
		}
	})
}

// walkTypedConditions visits every condition a typed attribute can appear in:
// the blocks walkBlockConditions covers plus constraint, state-machine,
// enrich, combine, cluster and find-similar selectors, detect `having` and
// `calculate ... where`, remediate if / while conditions and workflow step
// guards.
func walkTypedConditions(b ast.Block, fn func(ast.Condition)) {
	walkBlockConditions(b, fn)
	switch bb := b.(type) {
	case *ast.DetectBlock:
		for _, c := range bb.Having {
			walkCond(c, fn)
		}
		for _, calc := range bb.Calculate {
			for _, c := range calc.Where {
				walkCond(c, fn)
			}
		}
		walkRemediate(bb.Remediate, fn)
		if bb.Recommend != nil {
			for _, calc := range bb.Recommend.Calculate {
				for _, c := range calc.Where {
					walkCond(c, fn)
				}
			}
			walkRemediate(bb.Recommend.Remediate, fn)
		}
	case *ast.RecommendBlock:
		walkRemediate(bb.Remediate, fn)
	case *ast.WorkflowBlock:
		for _, st := range bb.Steps {
			if st.When != nil {
				walkCond(st.When, fn)
			}
		}
	case *ast.CombineBlock:
		walkSelector(bb.Selector, fn)
	case *ast.ClusterBlock:
		walkSelector(bb.Selector, fn)
	case *ast.SimilarBlock:
		walkSelector(bb.Selector, fn)
	case *ast.ConstraintBlock:
		walkSelector(bb.Selector, fn)
		walkCond(bb.Require, fn)
	case *ast.StateMachineBlock:
		walkSelector(bb.Selector, fn)
		for _, t := range bb.Transitions {
			walkCond(t.When, fn)
		}
		for _, inv := range bb.Invariants {
			walkCond(inv.Required, fn)
		}
	case *ast.EnrichBlock:
		walkSelector(bb.Selector, fn)
	}
}
