package tln

import (
	"context"
	"errors"
	"fmt"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/executor"
	"github.com/opentalon/tln-language/internal/factstore"
	"github.com/opentalon/tln-language/internal/imports"
	"github.com/opentalon/tln-language/internal/lexer"
	"github.com/opentalon/tln-language/internal/macro"
	"github.com/opentalon/tln-language/internal/parser"
	"github.com/opentalon/tln-language/internal/planner"
	"github.com/opentalon/tln-language/internal/validator"
)

// FactStore is the storage backend [Run] uses to evaluate detect /
// query blocks and to seed facts via [Seed]. Aliased from the
// executor's internal interface so the two stay in lockstep.
//
// Core ships only the in-process [NewMemoryStore]. Any other backend is a
// plugin implementing this interface — a store plugin (e.g. tln-datalevin,
// tln-db) selected via config/store.tln, or one passed to [WithFactStore]
// directly by an embedding host. See ADR 0013.
type FactStore = executor.FactStore

// ErrRequiresFactStore is returned by [RunWorkflow] when the program
// contains detect / query blocks that need a fact store. Switch to
// [Run] with [WithFactStore] on the same source.
var ErrRequiresFactStore = errors.New("tln: program contains detect/query blocks; use Run with a FactStore")

// WithFactStore installs a FactStore for [Run] and [Seed]. Required
// for programs containing detect or query blocks; ignored otherwise.
func WithFactStore(s FactStore) Option {
	return func(cfg *runConfig) { cfg.factStore = s }
}

// NewMemoryStore returns a fresh Prolog-style in-memory FactStore. It
// satisfies the same interface as the Datalevin client, so any code
// path that accepts a FactStore — Run, Seed, the executor — accepts a
// MemoryStore unchanged. Useful for tests, the REPL, and embedded
// deployments where a sidecar is overkill.
func NewMemoryStore() *factstore.MemoryStore {
	return factstore.NewMemoryStore()
}

// Run compiles and executes a full tln source (workflow + detect /
// query / ML primitives). Returns [ErrRequiresFactStore] when the
// program needs a fact store but none was wired up.
//
// Pipeline: lex → parse → validate → plan → execute.
// Compile-stage errors return *CompileError; runtime errors from
// MCP steps or the fact store surface as plain errors.
//
// A host that runs the same source many times compiles it once with
// [Compile] and calls [Program.Run] instead.
func Run(ctx context.Context, src string, opts ...Option) (*Result, error) {
	p, err := Compile(src, opts...)
	if err != nil {
		return nil, err
	}
	return p.Run(ctx, opts...)
}

// Program is a compiled tln source. It holds no run state: one Program
// may be run any number of times, concurrently, each run with its own
// options (fact store, tool resolver, hooks).
type Program struct {
	prog  *ast.Program
	plans map[string]*planner.QueryPlan
}

// Compile runs lex → parse → resolve imports → validate → plan once and
// returns the result for [Program.Run]. Only [WithFilename] applies here;
// the run options go to Run. Errors are *CompileError.
func Compile(src string, opts ...Option) (*Program, error) {
	cfg := &runConfig{file: "<tln>"}
	for _, opt := range opts {
		opt(cfg)
	}
	prog, plans, err := compileProgram(cfg.file, src)
	if err != nil {
		return nil, err
	}
	return &Program{prog: prog, plans: plans}, nil
}

// Run executes the compiled program as [Run] does its source.
func (p *Program) Run(ctx context.Context, opts ...Option) (*Result, error) {
	cfg := &runConfig{}
	for _, opt := range opts {
		opt(cfg)
	}

	if needsFactStore(p.plans) && cfg.factStore == nil {
		return nil, ErrRequiresFactStore
	}
	ctx = cfg.applyRunContext(ctx)

	exec := executor.NewExecutor(cfg.factStore)
	exec.Tools = effectiveResolver(cfg, p.prog)
	exec.ConfirmHook = cfg.confirm
	exec.ApprovalHook = cfg.approval
	exec.Queue = cfg.queue

	blocks, err := exec.RunAll(ctx, p.plans)
	if err != nil {
		return nil, err
	}

	result := newResult(blocks)
	if cfg.factStore != nil {
		// Best-effort name resolution: a fact store with no
		// :attr/name bindings returns an empty map and that's fine.
		// We don't surface a resolution error because a missing
		// names table is not a Run failure.
		if names, nerr := exec.ResolveNames(ctx, nil); nerr == nil {
			result.ResolvedNames = names
		}
	}

	return result, nil
}

// Seed parses a .tln.test source and pushes its facts into the
// given store. Returns the number of entities written.
//
// Separated from [Run] because the typical pattern is to seed once at
// startup and then Run programs many times against the same store.
// Takes src as a string (not an AST type) to keep internal packages
// out of the public surface.
func Seed(ctx context.Context, store FactStore, src string, opts ...Option) (int, error) {
	if store == nil {
		return 0, errors.New("tln: Seed requires a FactStore")
	}

	cfg := &runConfig{file: "<seed>"}
	for _, opt := range opts {
		opt(cfg)
	}

	tokens, lexDiags := lexer.Lex(cfg.file, src)
	if lexDiags.HasErrors() {
		return 0, &CompileError{Stage: "lex", Diags: lexDiags}
	}
	prog, parseDiags := parser.Parse(cfg.file, tokens)
	if parseDiags.HasErrors() {
		return 0, &CompileError{Stage: "parse", Diags: parseDiags}
	}

	exec := executor.NewExecutor(store)
	return exec.Seed(cfg.applyRunContext(ctx), prog)
}

// effectiveResolver picks the tool resolver for a run (ADR 0012 two-mode
// routing): a host-installed [WithToolResolver] wins outright; otherwise, if any
// plugin factories are registered, a connector-backed resolver built from the
// program's `connector` blocks; otherwise nil (tool calls are no-ops/stubs).
func effectiveResolver(cfg *runConfig, prog *ast.Program) ToolResolver {
	if cfg.mcp != nil {
		return cfg.mcp
	}
	if len(cfg.plugins) == 0 {
		return nil
	}
	return executor.NewConnectorResolver(extractConnectors(prog), cfg.plugins, cfg.env)
}

// extractConnectors projects the program's connector blocks into the executor's
// decoupled Connector form, mapping env "VAR" values to env references and
// everything else to literals.
func extractConnectors(prog *ast.Program) []executor.Connector {
	if prog == nil {
		return nil
	}
	var out []executor.Connector
	for _, b := range prog.Blocks {
		cb, ok := b.(*ast.ConnectorBlock)
		if !ok {
			continue
		}
		conn := executor.Connector{
			Name:   cb.Name,
			Plugin: cb.Plugin,
			Config: make(map[string]executor.ConnectorConfigValue, len(cb.Config)),
		}
		for k, v := range cb.Config {
			switch ev := v.(type) {
			case *ast.EnvExpr:
				conn.Config[k] = executor.ConnectorConfigValue{EnvVar: ev.Name}
			case *ast.LiteralExpr:
				conn.Config[k] = executor.ConnectorConfigValue{Literal: ev.Value}
			default:
				conn.Config[k] = executor.ConnectorConfigValue{Literal: fmt.Sprintf("%v", v)}
			}
		}
		out = append(out, conn)
	}
	return out
}

// compile runs lex → parse → resolve imports → validate → plan,
// returning a CompileError when any stage fails. Shared between
// Run and RunWorkflow.
//
// The `file` argument is used both as the diagnostic label and as the
// base path for relative import resolution. SDK callers that work
// from in-memory source (no on-disk path) should either avoid
// imports or pass absolute paths in their source.
func compile(file, src string) (map[string]*planner.QueryPlan, error) {
	_, plans, err := compileProgram(file, src)
	return plans, err
}

// compileProgram is compile plus the resolved *ast.Program, for callers
// (e.g. [NewSession]) that need the parsed blocks — on-blocks in
// particular — alongside the compiled plans. The program returned is the
// post-import-merge AST validated against.
func compileProgram(file, src string) (*ast.Program, map[string]*planner.QueryPlan, error) {
	tokens, lexDiags := lexer.Lex(file, src)
	if lexDiags.HasErrors() {
		return nil, nil, &CompileError{Stage: "lex", Diags: lexDiags}
	}
	prog, parseDiags := parser.Parse(file, tokens)
	if parseDiags.HasErrors() {
		return nil, nil, &CompileError{Stage: "parse", Diags: parseDiags}
	}
	if len(prog.Imports) > 0 {
		merged, importDiags := imports.Resolve(prog, file)
		if importDiags.HasErrors() {
			return nil, nil, &CompileError{Stage: "imports", Diags: importDiags}
		}
		prog = merged
	}
	// Compile-time macro expansion (ADR 0011): rewrite macros to a fixpoint
	// after imports (so imported macros are in scope) and before validation, so
	// everything downstream sees only ordinary, fully-expanded AST.
	expanded, macroDiags := macro.Expand(file, prog)
	if macroDiags.HasErrors() {
		return nil, nil, &CompileError{Stage: "macro", Diags: macroDiags}
	}
	prog = expanded
	if valDiags := validator.Validate(file, prog); valDiags.HasErrors() {
		return nil, nil, &CompileError{Stage: "validate", Diags: valDiags}
	}
	plans, planDiags := planner.Plan(prog)
	if planDiags.HasErrors() {
		return nil, nil, &CompileError{Stage: "plan", Diags: planDiags}
	}
	return prog, plans, nil
}
