package parser

import (
	"reflect"
	"testing"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/lexer"
)

// TestAttributeDeclParses covers every declared type, the one_of literal
// list, and a `where` refinement that runs straight into the next block.
func TestAttributeDeclParses(t *testing.T) {
	prog := mustParse(t, `attribute "recovery.pct" number where self >= 0 and self <= 100
attribute "day.type" one_of ["quality", "rest", -1, true]
attribute "checkin.sick" bool
attribute "athlete.name" string
attribute "due" date
rule "X" {
  for records where attr "recovery.pct" > 50
  do set_day_type "day" "rest"
}`)
	if len(prog.Blocks) != 6 {
		t.Fatalf("want 6 blocks, got %d", len(prog.Blocks))
	}
	pct := block[*ast.AttributeDecl](t, prog, 0)
	if pct.Name != "recovery.pct" || pct.Type != ast.AttrTypeNumber {
		t.Fatalf("bad header: %+v", pct)
	}
	and, ok := pct.Where.(*ast.LogicalCondition)
	if !ok || and.Op != "and" {
		t.Fatalf("refinement should be an and-condition, got %#v", pct.Where)
	}
	lo := and.Left.(*ast.CompareCondition)
	if id, ok := lo.Left.(*ast.IdentExpr); !ok || id.Name != "self" {
		t.Fatalf("refinement should reference self, got %#v", lo.Left)
	}
	day := block[*ast.AttributeDecl](t, prog, 1)
	if want := []any{"quality", "rest", -1.0, true}; day.Type != ast.AttrTypeOneOf || !reflect.DeepEqual(day.OneOf, want) {
		t.Fatalf("one_of: got %s %#v, want %#v", day.Type, day.OneOf, want)
	}
	for i, typ := range []string{ast.AttrTypeBool, ast.AttrTypeString, ast.AttrTypeDate} {
		if d := block[*ast.AttributeDecl](t, prog, 2+i); d.Type != typ || d.Where != nil {
			t.Fatalf("block %d: got %s (where %v), want %s", 2+i, d.Type, d.Where, typ)
		}
	}
	if r := block[*ast.RuleBlock](t, prog, 5); r.Name != "X" {
		t.Fatalf("rule after declarations should parse, got %q", r.Name)
	}
	if got := pct.BlockName(); got != "attribute recovery.pct" {
		t.Fatalf("BlockName = %q", got)
	}
}

// TestAttributeWordsStayIdentifiers pins the contextual-keyword choice:
// `attribute`, the type names and `self` remain ordinary identifiers inside
// conditions, so existing programs using them keep parsing.
func TestAttributeWordsStayIdentifiers(t *testing.T) {
	mustParse(t, `rule "R" {
  for records where attribute == "x" and number > 1 and string == "s" and self == "me" and one_of == 2 and bool == true
  do tag "r"
}`)
}

func TestAttributeDeclErrors(t *testing.T) {
	for name, src := range map[string]string{
		"unknown type":    `attribute "a" integer`,
		"missing type":    `attribute "a" "number"`,
		"non-literal":     `attribute "a" one_of [attr "b"]`,
		"unclosed one_of": `attribute "a" one_of ["x"`,
	} {
		tokens, ld := lexer.Lex("t.tln", src)
		if ld.HasErrors() {
			t.Fatalf("%s: lex errors: %v", name, ld)
		}
		if _, pd := Parse("t.tln", tokens); !pd.HasErrors() {
			t.Errorf("%s: expected a parse error for %q", name, src)
		}
	}
	// Recovery: a bad declaration does not swallow the next block.
	tokens, _ := lexer.Lex("t.tln", "attribute \"a\" integer\nattribute \"b\" bool")
	prog, pd := Parse("t.tln", tokens)
	if !pd.HasErrors() || len(prog.Blocks) != 1 {
		t.Fatalf("want one error and the second declaration kept, got %d blocks, diags %v", len(prog.Blocks), pd)
	}
	// A missing `]` stops at the next block instead of reading the rest
	// of the file as one_of members.
	tokens, _ = lexer.Lex("t.tln", "attribute \"a\" one_of [\"x\"\nattribute \"b\" bool\nrule \"R\" {\n  for records where type == \"x\"\n  do tag \"r\"\n}")
	prog, pd = Parse("t.tln", tokens)
	if len(pd) != 1 || len(prog.Blocks) != 3 {
		t.Fatalf("want one error and all three blocks, got %d blocks, diags %v", len(prog.Blocks), pd)
	}
}
