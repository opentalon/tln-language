// Package attrtypes enforces typed attribute declarations (refinement types):
//
//	attribute "recovery.pct" number where self >= 0 and self <= 100
//	attribute "day.type"     one_of ["quality", "steady", "rest"]
//
// One checker serves all three enforcement points — the validator (literals
// compared against a typed attribute), the test runner (`given` facts) and
// Session.Assert (host-supplied facts) — so a value is accepted or rejected
// identically wherever it shows up. The `where` refinement is evaluated by
// the shared condition evaluator in internal/constraints with `self` bound
// to the value; there is no second evaluator. See docs/attributes.md.
package attrtypes

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/constraints"
	"github.com/opentalon/tln-language/internal/gen"
)

// SelfName is the identifier a refinement uses for the value under test.
const SelfName = "self"

// Schema indexes a program's attribute declarations by attribute name.
type Schema map[string]*ast.AttributeDecl

// FromBlocks collects the attribute declarations among blocks, including
// those inside a `module`: an attribute name is a fact key, global to the
// program, so a module's declaration keeps its unqualified name. When an
// attribute is declared twice the first declaration wins; the validator
// reports the duplicate.
func FromBlocks(blocks []ast.Block) Schema {
	s := Schema{}
	for _, d := range Decls(blocks) {
		if _, dup := s[d.Name]; !dup {
			s[d.Name] = d
		}
	}
	return s
}

// Decls returns every attribute declaration among blocks, in source order,
// descending into modules.
func Decls(blocks []ast.Block) []*ast.AttributeDecl {
	var out []*ast.AttributeDecl
	for _, b := range blocks {
		switch bb := b.(type) {
		case *ast.AttributeDecl:
			out = append(out, bb)
		case *ast.ModuleBlock:
			out = append(out, Decls(bb.Members)...)
		}
	}
	return out
}

// Lookup returns the declaration for a fact attribute, or nil when the
// attribute is undeclared (untyped). The store writes `attr "x"` as
// ":attr/x" — and hosts may use either spelling — so the prefix is ignored.
func (s Schema) Lookup(attribute string) *ast.AttributeDecl {
	if len(s) == 0 {
		return nil
	}
	return s[strings.TrimPrefix(attribute, ":attr/")]
}

// Describe renders a declaration as `attribute "name" TYPE [where ...]`, the
// form every diagnostic quotes.
func Describe(d *ast.AttributeDecl) string {
	return fmt.Sprintf("attribute %q is declared %s", d.Name, gen.AttributeType(d))
}

// Kind is the base value kind of a declaration: "number", "string", "bool"
// or "date". A one_of takes the kind of its members, or "" when they mix
// kinds (or the list is empty).
func Kind(d *ast.AttributeDecl) string {
	if d.Type != ast.AttrTypeOneOf {
		return d.Type
	}
	kind := ""
	for _, m := range d.OneOf {
		k := valueKind(m)
		if kind != "" && k != kind {
			return ""
		}
		kind = k
	}
	return kind
}

// valueKind classifies a Go value by tln value kind; "" for anything else.
func valueKind(v any) string {
	switch v.(type) {
	case string:
		return ast.AttrTypeString
	case bool:
		return ast.AttrTypeBool
	case time.Time:
		return ast.AttrTypeDate
	}
	if _, ok := toFloat(v); ok {
		return ast.AttrTypeNumber
	}
	return ""
}

// TypeError reports whether v has the declaration's base kind, ignoring
// one_of membership and the refinement. A string satisfies `date` when it
// parses as a date (RFC 3339 or YYYY-MM-DD).
func TypeError(d *ast.AttributeDecl, v any) error {
	want := Kind(d)
	if want == "" {
		return nil // mixed one_of: membership alone decides
	}
	if want == ast.AttrTypeDate {
		if _, ok := constraints.CoerceDate(v); ok {
			return nil
		}
		return fmt.Errorf("%s, got %s", Describe(d), render(v))
	}
	if valueKind(v) != want {
		return fmt.Errorf("%s, got %s", Describe(d), render(v))
	}
	return nil
}

// Check validates one value against a declaration: its kind, one_of
// membership, then the `where` refinement. A list value (a slice or array
// of any element type) is checked element by element, so a list-valued
// attribute declared `string` must hold only strings. Returns nil when the
// value conforms.
func Check(d *ast.AttributeDecl, v any) error {
	return check(d, v, true)
}

// CheckStatic is Check for the validator: a refinement that reads `today`
// or `now()` is skipped, because whether a literal satisfies it depends on
// the day the program runs, not the day it compiles. Kind and one_of
// membership are still checked.
func CheckStatic(d *ast.AttributeDecl, v any) error {
	return check(d, v, !TimeDependent(d))
}

func check(d *ast.AttributeDecl, v any, refine bool) error {
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		for i := 0; i < rv.Len(); i++ {
			if err := checkScalar(d, rv.Index(i).Interface(), refine); err != nil {
				return err
			}
		}
		return nil
	}
	return checkScalar(d, v, refine)
}

// TimeDependent reports whether a declaration's refinement reads the clock
// (`today`, `now()`, `days_until(...)`).
func TimeDependent(d *ast.AttributeDecl) bool {
	found := false
	var expr func(e ast.Expr)
	expr = func(e ast.Expr) {
		switch ee := e.(type) {
		case *ast.TodayExpr:
			found = true
		case *ast.UnaryExpr:
			expr(ee.Operand)
		case *ast.BinaryExpr:
			expr(ee.Left)
			expr(ee.Right)
		case *ast.CallExpr:
			if ee.Func == "now" || ee.Func == "days_until" {
				found = true
			}
			for _, a := range ee.Args {
				expr(a)
			}
		}
	}
	var cond func(c ast.Condition)
	cond = func(c ast.Condition) {
		switch cc := c.(type) {
		case *ast.LogicalCondition:
			cond(cc.Left)
			cond(cc.Right)
		case *ast.NotCondition:
			cond(cc.Inner)
		case *ast.CompareCondition:
			expr(cc.Left)
			expr(cc.Right)
		case *ast.MembershipCondition:
			expr(cc.Expr)
			for _, m := range cc.Members {
				expr(m)
			}
		}
	}
	if d.Where != nil {
		cond(d.Where)
	}
	return found
}

func checkScalar(d *ast.AttributeDecl, v any, refine bool) error {
	if v == nil {
		return fmt.Errorf("%s, got no value", Describe(d))
	}
	if err := TypeError(d, v); err != nil {
		return err
	}
	if d.Type == ast.AttrTypeOneOf {
		for _, m := range d.OneOf {
			if equal(m, v) {
				return nil
			}
		}
		return fmt.Errorf("%s: %s is not one of its values", Describe(d), render(v))
	}
	if d.Where == nil || !refine {
		return nil
	}
	ok, err := constraints.EvalConditionAt(d.Where, map[string]any{SelfName: normalize(d, v)}, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("%s: cannot check %s against the refinement: %v", Describe(d), render(v), err)
	}
	if !ok {
		return fmt.Errorf("%s: %s violates the refinement", Describe(d), render(v))
	}
	return nil
}

// normalize converts a conforming value to the form the condition evaluator
// compares: numbers to float64 (the evaluator knows only a few Go numeric
// types) and dates to time.Time (so `self >= "2024-01-01"` is chronological
// rather than a string comparison).
func normalize(d *ast.AttributeDecl, v any) any {
	switch Kind(d) {
	case ast.AttrTypeNumber:
		if f, ok := toFloat(v); ok {
			return f
		}
	case ast.AttrTypeDate:
		if t, ok := constraints.CoerceDate(v); ok {
			return t
		}
	}
	return v
}

func render(v any) string {
	switch x := v.(type) {
	case nil:
		return "no value"
	case string:
		return fmt.Sprintf("string %q", x)
	case bool:
		return fmt.Sprintf("bool %v", x)
	case time.Time:
		return "date " + x.Format("2006-01-02")
	}
	if f, ok := toFloat(v); ok {
		return fmt.Sprintf("number %v", f)
	}
	return fmt.Sprintf("%T %v", v, v)
}

func equal(a, b any) bool {
	if af, ok := toFloat(a); ok {
		if bf, ok := toFloat(b); ok {
			return af == bf
		}
		return false
	}
	return a == b
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}

// ─── Interval reasoning ───────────────────────────────────────────────────────

// Interval is a set of numbers between Lo and Hi; an infinite bound is
// math.Inf. The validator intersects a declaration's range with the set a
// comparison selects to prove the comparison can never hold.
type Interval struct {
	Lo, Hi         float64
	LoOpen, HiOpen bool // true when the bound itself is excluded
}

// All is the unbounded interval.
var All = Interval{Lo: math.Inf(-1), Hi: math.Inf(1)}

// Bound returns the set of x satisfying `x OP c`. `!=` has no interval form.
func Bound(op string, c float64) (Interval, bool) {
	i := All
	switch op {
	case ">":
		i.Lo, i.LoOpen = c, true
	case ">=":
		i.Lo = c
	case "<":
		i.Hi, i.HiOpen = c, true
	case "<=":
		i.Hi = c
	case "==":
		i.Lo, i.Hi = c, c
	default:
		return i, false
	}
	return i, true
}

// Flip mirrors a comparison operator so `c OP x` reads as `x Flip(OP) c`.
func Flip(op string) string {
	switch op {
	case ">":
		return "<"
	case ">=":
		return "<="
	case "<":
		return ">"
	case "<=":
		return ">="
	}
	return op
}

// Intersect returns the overlap of two intervals.
func (i Interval) Intersect(j Interval) Interval {
	out := i
	if j.Lo > out.Lo || (j.Lo == out.Lo && j.LoOpen) {
		out.Lo, out.LoOpen = j.Lo, j.LoOpen
	}
	if j.Hi < out.Hi || (j.Hi == out.Hi && j.HiOpen) {
		out.Hi, out.HiOpen = j.Hi, j.HiOpen
	}
	return out
}

// Empty reports whether no number lies in the interval.
func (i Interval) Empty() bool {
	if i.Lo > i.Hi {
		return true
	}
	return i.Lo == i.Hi && (i.LoOpen || i.HiOpen)
}

// String describes the interval in words: "at most 100", "between 0 and 100".
func (i Interval) String() string {
	lo, hi := !math.IsInf(i.Lo, -1), !math.IsInf(i.Hi, 1)
	loWord, hiWord := "at least", "at most"
	if i.LoOpen {
		loWord = "greater than"
	}
	if i.HiOpen {
		hiWord = "less than"
	}
	switch {
	case lo && hi && i.Lo == i.Hi:
		return fmt.Sprintf("exactly %v", i.Lo)
	case lo && hi && !i.LoOpen && !i.HiOpen:
		return fmt.Sprintf("between %v and %v", i.Lo, i.Hi)
	case lo && hi:
		return fmt.Sprintf("%s %v and %s %v", loWord, i.Lo, hiWord, i.Hi)
	case lo:
		return fmt.Sprintf("%s %v", loWord, i.Lo)
	case hi:
		return fmt.Sprintf("%s %v", hiWord, i.Hi)
	}
	return "any number"
}

// Range derives the numeric range a `number` declaration's refinement
// guarantees, from its top-level `and`-joined `self OP literal` bounds.
// Conjuncts of any other shape are ignored: dropping a conjunct only widens
// the range, so a comparison proven impossible against it is impossible
// against the full refinement too. ok is false when no bound was found.
func Range(d *ast.AttributeDecl) (Interval, bool) {
	if d.Type != ast.AttrTypeNumber || d.Where == nil {
		return All, false
	}
	out, found := All, false
	var walk func(c ast.Condition)
	walk = func(c ast.Condition) {
		switch cc := c.(type) {
		case *ast.LogicalCondition:
			if cc.Op == "and" {
				walk(cc.Left)
				walk(cc.Right)
			}
		case *ast.CompareCondition:
			op := cc.Op
			lit, ok := NumberLiteral(cc.Right)
			if !isSelf(cc.Left) || !ok {
				lit, ok = NumberLiteral(cc.Left)
				if !isSelf(cc.Right) || !ok {
					return
				}
				op = Flip(op)
			}
			if b, ok := Bound(op, lit); ok {
				out = out.Intersect(b)
				found = true
			}
		}
	}
	walk(d.Where)
	return out, found
}

func isSelf(e ast.Expr) bool {
	id, ok := e.(*ast.IdentExpr)
	return ok && id.Name == SelfName
}

// NumberLiteral returns the value of a numeric literal, including a negated
// one (`-5` parses as a unary minus over a literal).
func NumberLiteral(e ast.Expr) (float64, bool) {
	switch ee := e.(type) {
	case *ast.LiteralExpr:
		return toFloat(ee.Value)
	case *ast.UnaryExpr:
		if ee.Op == "-" {
			if f, ok := NumberLiteral(ee.Operand); ok {
				return -f, true
			}
		}
	}
	return 0, false
}
