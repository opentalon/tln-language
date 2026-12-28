package attrtypes

import (
	"strings"
	"testing"
	"time"

	"github.com/opentalon/tln-language/internal/lexer"
	"github.com/opentalon/tln-language/internal/parser"
)

func schemaOf(t *testing.T, src string) Schema {
	t.Helper()
	tokens, ld := lexer.Lex("t.tln", src)
	if ld.HasErrors() {
		t.Fatalf("lex: %v", ld)
	}
	prog, pd := parser.Parse("t.tln", tokens)
	if pd.HasErrors() {
		t.Fatalf("parse: %v", pd)
	}
	return FromBlocks(prog.Blocks)
}

func TestCheck(t *testing.T) {
	s := schemaOf(t, `
attribute "pct"  number where self >= 0 and self <= 100
attribute "day"  one_of ["quality", "rest"]
attribute "sick" bool
attribute "name" string where self != ""
attribute "due"  date where self >= "2020-01-01"
attribute "tags" string
attribute "load" number where self >= 0
attribute "cal"  date where self in ["2024-01-01", "2024-02-01"]
attribute "off"  date where self not in ["2024-12-25"]
`)
	for _, c := range []struct {
		attr string
		val  any
		want string // "" = conforms; otherwise a substring of the error
	}{
		{"pct", 42.0, ""},
		{"pct", 42, ""},
		{"pct", uint8(7), ""},
		{"pct", 150.0, `number 150 violates the refinement`},
		{"pct", "42", `is declared number where self >= 0 and self <= 100, got string "42"`},
		{"pct", nil, "got no value"},
		{"day", "rest", ""},
		{"day", "recvery", `string "recvery" is not one of its values`},
		{"day", 1.0, `got number 1`},
		{"sick", false, ""},
		{"sick", "no", `is declared bool`},
		{"name", "Ann", ""},
		{"name", "", "violates the refinement"},
		{"due", "2024-05-01", ""},
		{"due", time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC), ""},
		{"due", "2019-12-31", "violates the refinement"},
		{"due", "soon", `got string "soon"`},
		{"tags", []any{"a", "b"}, ""},
		{"tags", []any{"a", 3.0}, "got number 3"},
		{"load", []float64{1, 2}, ""},
		{"load", []int{1, -2}, "number -2 violates the refinement"},
		{"load", [2]int{1, 2}, ""},
		{"cal", "2024-01-01", ""},
		{"cal", time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC), ""},
		{"cal", "2024-03-01", "violates the refinement"},
		{"off", "2024-12-24", ""},
		{"off", "2024-12-25", "violates the refinement"},
	} {
		err := Check(s.Lookup(c.attr), c.val)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s=%v: unexpected error %v", c.attr, c.val, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s=%v: want error containing %q, got %v", c.attr, c.val, c.want, err)
		}
	}
}

func TestLookupIgnoresStorePrefix(t *testing.T) {
	s := schemaOf(t, `attribute "pct" number`)
	if s.Lookup(":attr/pct") == nil || s.Lookup("pct") == nil {
		t.Fatal("both spellings of the attribute should resolve")
	}
	if s.Lookup("other") != nil {
		t.Fatal("undeclared attribute should be untyped")
	}
}

func TestRange(t *testing.T) {
	s := schemaOf(t, `
attribute "a" number where self >= 0 and self <= 100
attribute "b" number where 10 < self and self != 50
attribute "c" number where self >= 0 or self <= -10
attribute "d" string where self != ""
`)
	if r, ok := Range(s["a"]); !ok || r.String() != "between 0 and 100" {
		t.Fatalf("a: got %v %v", r, ok)
	}
	if r, ok := Range(s["b"]); !ok || r.String() != "greater than 10" {
		t.Fatalf("b: got %v %v", r, ok)
	}
	if _, ok := Range(s["c"]); ok {
		t.Fatal("c: a disjunction yields no range")
	}
	if _, ok := Range(s["d"]); ok {
		t.Fatal("d: non-number declarations have no range")
	}
	r, _ := Range(s["a"])
	gt, _ := Bound(">", 100)
	ge, _ := Bound(">=", 100)
	if !r.Intersect(gt).Empty() || r.Intersect(ge).Empty() {
		t.Fatal("> 100 should be impossible, >= 100 possible")
	}
}
