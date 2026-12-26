package parser

import (
	"strings"
	"testing"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/lexer"
)

// TestUntrustedParses checks the bodyless `untrusted "server"` declaration,
// which may repeat and sit between other blocks.
func TestUntrustedParses(t *testing.T) {
	prog := mustParse(t, `untrusted "llm"
detect "x" {
  for records where type == "v"
  flag matching items
}
untrusted "chat"`)
	if len(prog.Blocks) != 3 {
		t.Fatalf("want 3 blocks, got %d", len(prog.Blocks))
	}
	if u := block[*ast.UntrustedBlock](t, prog, 0); u.Server != "llm" {
		t.Fatalf("server = %q, want llm", u.Server)
	}
	if u := block[*ast.UntrustedBlock](t, prog, 2); u.Server != "chat" {
		t.Fatalf("server = %q, want chat", u.Server)
	}
}

func TestUntrustedRequiresString(t *testing.T) {
	tokens, ld := lexer.Lex("test.tln", `untrusted llm`)
	if ld.HasErrors() {
		t.Fatalf("lex errors: %v", ld)
	}
	_, pd := Parse("test.tln", tokens)
	if !pd.HasErrors() || !strings.Contains(pd[0].Message, "server name string") {
		t.Fatalf("expected a server-name error, got %v", pd)
	}
}
