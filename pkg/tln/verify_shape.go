package tln

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/opentalon/tln-language/internal/ast"
)

// verifyField is one fact a rule condition reads off its record: a bare
// identifier (`status`) is :record/<name>, `attr "x"` is :attr/x.
type verifyField struct {
	record bool
	name   string
}

func (f verifyField) attribute() string {
	if f.record {
		return ":record/" + f.name
	}
	return ":attr/" + f.name
}

// shapeCollector walks rule conditions — following `is "define"` and
// derived predicates — and gathers the literals each field is compared
// against. It interprets nothing: the values only seed candidate records
// the real engine then evaluates.
type shapeCollector struct {
	defines    map[string]*ast.DefineBlock
	derives    map[string]*ast.DeriveBlock
	thresholds map[string]float64

	types  []string
	fields []verifyField
	seen   map[verifyField]bool
	nums   map[verifyField][]float64
	strs   map[verifyField][]string
	bools  map[verifyField]bool
	consts []float64       // constants in arithmetic over fields
	numRel [][]verifyField // fields ordered or combined arithmetically
	eqRel  [][2]verifyField

	walking map[string]bool
	skip    string // first reason the rule can't be searched
}

func newShapeCollector(prog *ast.Program) *shapeCollector {
	c := &shapeCollector{
		defines:    map[string]*ast.DefineBlock{},
		derives:    map[string]*ast.DeriveBlock{},
		thresholds: map[string]float64{},
		seen:       map[verifyField]bool{},
		nums:       map[verifyField][]float64{},
		strs:       map[verifyField][]string{},
		bools:      map[verifyField]bool{},
		walking:    map[string]bool{},
	}
	for _, b := range prog.Blocks {
		switch bb := b.(type) {
		case *ast.DefineBlock:
			c.defines[bb.Name] = bb
		case *ast.DeriveBlock:
			c.derives[bb.Name] = bb
		case *ast.ThresholdBlock:
			c.thresholds[bb.Name] = bb.Value
		}
	}
	return c
}

// ruleSkipReason reports why a rule is outside what a one-record search
// can say anything about, or "" when it can be searched.
func ruleSkipReason(prog *ast.Program, r *ast.RuleBlock) string {
	c := newShapeCollector(prog)
	c.rule(r)
	return c.skip
}

func (c *shapeCollector) fail(reason string) {
	if c.skip == "" {
		c.skip = reason
	}
}

func (c *shapeCollector) rule(r *ast.RuleBlock) {
	if r.Selector == nil {
		c.fail("matches on `when` (context / tool_action), not on a record")
		return
	}
	for _, cond := range r.Selector.Conditions {
		c.cond(cond)
	}
	if r.When != nil {
		c.fail("has a `when` condition alongside its record selector")
	}
}

func (c *shapeCollector) cond(cond ast.Condition) {
	switch cc := cond.(type) {
	case nil:
	case *ast.LogicalCondition:
		c.cond(cc.Left)
		c.cond(cc.Right)
	case *ast.NotCondition:
		c.cond(cc.Inner)
	case *ast.CompareCondition:
		c.compare(cc.Left, cc.Op, cc.Right)
	case *ast.MembershipCondition:
		f, ok := c.fieldOf(cc.Expr)
		if !ok {
			c.fail("tests membership of a computed value")
			return
		}
		for _, m := range cc.Members {
			if v, ok := c.constant(m); ok {
				c.literal(f, v)
			} else {
				c.fail("membership list holds a non-literal")
			}
		}
	case *ast.StringMatchCondition:
		f, ok := c.fieldOf(cc.Subject)
		if !ok {
			c.fail("string-matches a computed value")
			return
		}
		c.literal(f, cc.Value)
	case *ast.IsCondition:
		def, ok := c.defines[cc.Name]
		if !ok {
			c.fail(fmt.Sprintf("`is %q` names no define", cc.Name))
			return
		}
		if len(def.Params) > 0 || def.ForEach != nil {
			c.fail(fmt.Sprintf("define %q takes parameters or iterates", cc.Name))
			return
		}
		key := "define:" + cc.Name
		if c.walking[key] {
			return
		}
		c.walking[key] = true
		for _, dc := range def.Conditions {
			c.cond(dc)
		}
		delete(c.walking, key)
	case *ast.PredicateCallCondition:
		d, ok := c.derives[cc.Name]
		if !ok {
			c.fail(fmt.Sprintf("predicate %s() is not derived here", cc.Name))
			return
		}
		key := "derive:" + cc.Name
		if c.walking[key] {
			return
		}
		c.walking[key] = true
		for _, dc := range d.Selector.Conditions {
			c.cond(dc)
		}
		delete(c.walking, key)
	case *ast.HasCondition:
		c.fail("reads more than one record (`has`)")
	case *ast.AnomalyCondition:
		c.fail("`is anomaly` needs history")
	case *ast.CorrelationCondition:
		c.fail("`correlates_with` needs history")
	case *ast.TemporalCondition:
		c.fail("`" + cc.Op + "` depends on fact timestamps")
	case *ast.ChangedToCondition:
		c.fail("`changed_to` needs history")
	case *ast.AsOfCondition:
		c.fail("`was … ago` needs history")
	case *ast.EventSequenceCondition, *ast.RecordSequenceCondition:
		c.fail("sequence condition spans records")
	case *ast.BlockMatchesCondition:
		c.fail("depends on another block's matches")
	default:
		c.fail(fmt.Sprintf("unsupported condition %T", cond))
	}
}

func (c *shapeCollector) compare(l ast.Expr, op string, r ast.Expr) {
	c.checkExpr(l)
	c.checkExpr(r)
	if c.skip != "" {
		return
	}
	lf, lok := c.fieldOf(l)
	rf, rok := c.fieldOf(r)
	lv, lc := c.constant(l)
	rv, rc := c.constant(r)
	switch {
	case lok && rc:
		c.literal(lf, rv)
	case rok && lc:
		c.literal(rf, lv)
	case lok && rok:
		if op == "==" || op == "!=" {
			c.eqRel = append(c.eqRel, [2]verifyField{lf, rf})
		} else {
			c.numRel = append(c.numRel, []verifyField{lf, rf})
		}
	default:
		// A string builtin over one field against a literal: seed the
		// field with the literal and its case variants.
		if call, s, ok := caseCall(l, r); ok {
			if f, ok := c.fieldOf(call.Args[0]); ok {
				c.literal(f, s)
				c.literal(f, strings.ToUpper(s))
				c.literal(f, strings.ToLower(s))
				return
			}
		}
		// Arithmetic over fields: relate them all numerically, and keep
		// the constants so offsets like `+ 100` are reachable.
		var group []verifyField
		c.walkFields(l, &group)
		c.walkFields(r, &group)
		c.walkConsts(l)
		c.walkConsts(r)
		if len(group) > 0 {
			c.numRel = append(c.numRel, group)
		}
	}
}

// caseCall matches upper/lower/trim(<field>) compared to a string literal.
func caseCall(l, r ast.Expr) (*ast.CallExpr, string, bool) {
	call, ok := l.(*ast.CallExpr)
	lit, ok2 := r.(*ast.LiteralExpr)
	if !ok || !ok2 {
		call, ok = r.(*ast.CallExpr)
		lit, ok2 = l.(*ast.LiteralExpr)
	}
	if !ok || !ok2 || len(call.Args) != 1 {
		return nil, "", false
	}
	s, isStr := lit.Value.(string)
	switch call.Func {
	case "upper", "lower", "trim":
		return call, s, isStr
	}
	return nil, "", false
}

// checkExpr fails the rule when an expression depends on anything but
// the record's own facts and constants.
func (c *shapeCollector) checkExpr(e ast.Expr) {
	switch ee := e.(type) {
	case nil, *ast.AttrExpr, *ast.IdentExpr, *ast.LiteralExpr:
	case *ast.ThresholdRefExpr:
		if _, ok := c.thresholds[ee.Name]; !ok {
			c.fail(fmt.Sprintf("threshold %q is not declared here", ee.Name))
		}
	case *ast.BinaryExpr:
		c.checkExpr(ee.Left)
		c.checkExpr(ee.Right)
	case *ast.UnaryExpr:
		c.checkExpr(ee.Operand)
	case *ast.LearnedThresholdExpr:
		c.fail("`learned_threshold` needs history")
	case *ast.ContextExpr:
		c.fail("reads context." + ee.Field)
	case *ast.StepResultExpr:
		c.fail("reads a workflow step result")
	case *ast.TodayExpr:
		c.fail("compares against `today`")
	case *ast.CallExpr:
		switch ee.Func {
		case "upper", "lower", "trim":
			for _, a := range ee.Args {
				c.checkExpr(a)
			}
		default:
			c.fail(fmt.Sprintf("uses %s(), whose inputs verify can't enumerate", ee.Func))
		}
	default:
		c.fail(fmt.Sprintf("uses an unsupported expression %T", e))
	}
}

func (c *shapeCollector) fieldOf(e ast.Expr) (verifyField, bool) {
	var f verifyField
	switch ee := e.(type) {
	case *ast.AttrExpr:
		f = verifyField{name: ee.Name}
	case *ast.IdentExpr:
		f = verifyField{record: true, name: ee.Name}
	default:
		return f, false
	}
	if !f.isType() && !c.seen[f] {
		c.seen[f] = true
		c.fields = append(c.fields, f)
	}
	return f, true
}

func (f verifyField) isType() bool { return f.record && f.name == "type" }

func (c *shapeCollector) walkFields(e ast.Expr, out *[]verifyField) {
	switch ee := e.(type) {
	case *ast.AttrExpr, *ast.IdentExpr:
		if f, ok := c.fieldOf(e); ok {
			*out = append(*out, f)
		}
	case *ast.BinaryExpr:
		c.walkFields(ee.Left, out)
		c.walkFields(ee.Right, out)
	case *ast.UnaryExpr:
		c.walkFields(ee.Operand, out)
	case *ast.CallExpr:
		for _, a := range ee.Args {
			c.walkFields(a, out)
		}
	}
}

func (c *shapeCollector) walkConsts(e ast.Expr) {
	if v, ok := c.constant(e); ok {
		if n, ok := v.(float64); ok {
			c.consts = append(c.consts, n)
		}
		return
	}
	switch ee := e.(type) {
	case *ast.BinaryExpr:
		c.walkConsts(ee.Left)
		c.walkConsts(ee.Right)
	case *ast.UnaryExpr:
		c.walkConsts(ee.Operand)
	}
}

// constant folds a literal, a declared threshold, or arithmetic over
// them to its value.
func (c *shapeCollector) constant(e ast.Expr) (any, bool) {
	switch ee := e.(type) {
	case *ast.LiteralExpr:
		switch v := ee.Value.(type) {
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		case float64, string, bool:
			return v, true
		}
		return nil, false
	case *ast.ThresholdRefExpr:
		v, ok := c.thresholds[ee.Name]
		return v, ok
	case *ast.UnaryExpr:
		v, ok := c.constant(ee.Operand)
		n, isNum := v.(float64)
		if !ok || !isNum || ee.Op != "-" {
			return nil, false
		}
		return -n, true
	case *ast.BinaryExpr:
		lv, lok := c.constant(ee.Left)
		rv, rok := c.constant(ee.Right)
		l, lnum := lv.(float64)
		r, rnum := rv.(float64)
		if !lok || !rok || !lnum || !rnum {
			return nil, false
		}
		switch ee.Op {
		case "+":
			return l + r, true
		case "-":
			return l - r, true
		case "*":
			return l * r, true
		case "/":
			if r != 0 {
				return l / r, true
			}
		}
	}
	return nil, false
}

func (c *shapeCollector) literal(f verifyField, v any) {
	if f.isType() {
		if s, ok := v.(string); ok && !containsStr(c.types, s) {
			c.types = append(c.types, s)
		}
		return
	}
	switch vv := v.(type) {
	case float64:
		c.nums[f] = append(c.nums[f], vv)
	case string:
		if !containsStr(c.strs[f], vv) {
			c.strs[f] = append(c.strs[f], vv)
		}
	case bool:
		c.bools[f] = true
	default:
		c.fail(fmt.Sprintf("compares against a %T literal", v))
	}
}

func containsStr(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// verifyDomain is the candidate space: each field's values (nil = the
// fact is absent) and the record types to try.
type verifyDomain struct {
	types  []string
	fields []verifyField
	values [][]any
}

// size is the number of candidate records, saturating at limit+1.
func (d *verifyDomain) size(limit int) int {
	n := len(d.types)
	for _, vs := range d.values {
		n *= len(vs)
		if n > limit {
			return limit + 1
		}
	}
	return n
}

// domain turns the collected literals into candidate values: v-1, v, v+1
// and midpoints for numbers, the literals plus one non-matching string
// for strings, both booleans, and unset for every field.
func (c *shapeCollector) domain() *verifyDomain {
	nums := map[verifyField][]float64{}
	strs := map[verifyField][]string{}
	for _, f := range c.fields {
		nums[f] = append([]float64(nil), c.nums[f]...)
		strs[f] = append([]string(nil), c.strs[f]...)
	}
	// attr == attr: share whatever either side is compared to, so the two
	// can be equal or differ; with nothing to share, two strings do.
	for _, p := range c.eqRel {
		a, b := p[0], p[1]
		if a.isType() || b.isType() {
			continue
		}
		ns := append(append([]float64(nil), nums[a]...), nums[b]...)
		ss := append(append([]string(nil), strs[a]...), strs[b]...)
		if len(ns) == 0 && len(ss) == 0 && !c.bools[a] && !c.bools[b] {
			ss = []string{"a", "b"}
		}
		nums[a], nums[b] = ns, ns
		strs[a], strs[b] = dedupeStrs(ss), dedupeStrs(ss)
	}
	// Ordered / arithmetic relations: every member sees the others'
	// literals, the arithmetic constants, and a small spread.
	for _, g := range c.numRel {
		base := []float64{0, 1, 2}
		base = append(base, c.consts...)
		for _, f := range g {
			base = append(base, c.nums[f]...)
		}
		for _, f := range g {
			if !f.isType() {
				nums[f] = append(nums[f], base...)
			}
		}
	}

	d := &verifyDomain{types: c.types}
	if len(d.types) == 0 {
		d.types = []string{"record"}
	}
	for _, f := range c.fields {
		vals := []any{nil}
		if c.bools[f] {
			vals = append(vals, false, true)
		}
		for _, n := range expandNums(nums[f]) {
			vals = append(vals, n)
		}
		if ss := strs[f]; len(ss) > 0 {
			for _, s := range ss {
				vals = append(vals, s)
			}
			vals = append(vals, nonMatching(ss))
		}
		if len(vals) == 1 {
			vals = append(vals, "a")
		}
		d.fields = append(d.fields, f)
		d.values = append(d.values, vals)
	}
	return d
}

func expandNums(lits []float64) []float64 {
	if len(lits) == 0 {
		return nil
	}
	set := map[float64]bool{}
	for _, v := range lits {
		set[v-1], set[v], set[v+1] = true, true, true
	}
	distinct := dedupeNums(lits)
	for i := 1; i < len(distinct); i++ {
		set[(distinct[i-1]+distinct[i])/2] = true
	}
	out := make([]float64, 0, len(set))
	for v := range set {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			out = append(out, v)
		}
	}
	sort.Float64s(out)
	return out
}

func dedupeNums(in []float64) []float64 {
	out := append([]float64(nil), in...)
	sort.Float64s(out)
	j := 0
	for i, v := range out {
		if i == 0 || v != out[j-1] {
			out[j] = v
			j++
		}
	}
	return out[:j]
}

func dedupeStrs(in []string) []string {
	var out []string
	for _, s := range in {
		if !containsStr(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// nonMatching picks a string that equals, contains, and is contained by
// none of the literals.
func nonMatching(lits []string) string {
	for _, cand := range []string{"other", "~", "~~~", "#other#"} {
		ok := true
		for _, l := range lits {
			if l == cand || (l != "" && strings.Contains(cand, l)) || strings.Contains(l, cand) {
				ok = false
				break
			}
		}
		if ok {
			return cand
		}
	}
	return "\x00other"
}
