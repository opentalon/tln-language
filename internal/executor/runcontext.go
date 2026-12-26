package executor

import (
	"reflect"

	"github.com/opentalon/tln-language/internal/ast"
	"github.com/opentalon/tln-language/internal/constraints"
)

// ContextVar is the block-scope key holding the run context — the map
// `context.<key>` resolves against. It follows the step-result convention
// ("<name>_result"), so `context.x` and the scope a workflow guard sees
// read the same map. RunWithPresets seeds it from the ctx's run context
// (factstore.WithRunContext) unless a preset already supplies it.
const ContextVar = "context_result"

// contextScope returns the run context held in a block's variable scope.
func contextScope(vars map[string]any) map[string]any {
	m, _ := vars[ContextVar].(map[string]any)
	return m
}

// withContextScope returns a shallow copy of record with the run context
// injected under constraints.ContextScopeKey, so the shared evaluator can
// resolve `context.<key>`. The copy keeps the NUL-keyed slot out of the
// caller's row (which may be logged or rendered).
func withContextScope(record map[string]any, runCtx map[string]any) map[string]any {
	out := make(map[string]any, len(record)+1)
	for k, v := range record {
		out[k] = v
	}
	if runCtx != nil {
		out[constraints.ContextScopeKey] = runCtx
	}
	return out
}

var contextExprType = reflect.TypeOf((*ast.ContextExpr)(nil))

// readsContext reports whether a condition references `context.<key>`
// anywhere in its tree. It walks the AST by reflection so every condition
// and expression shape is covered without a per-type switch that could
// fall behind the AST.
func readsContext(c ast.Condition) bool {
	return reflectFind(reflect.ValueOf(c), map[uintptr]bool{})
}

func reflectFind(v reflect.Value, seen map[uintptr]bool) bool {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return false
		}
		return reflectFind(v.Elem(), seen)
	case reflect.Pointer:
		if v.IsNil() {
			return false
		}
		if v.Type() == contextExprType {
			return true
		}
		if seen[v.Pointer()] {
			return false
		}
		seen[v.Pointer()] = true
		return reflectFind(v.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if reflectFind(v.Field(i), seen) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if reflectFind(v.Index(i), seen) {
				return true
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if reflectFind(iter.Value(), seen) {
				return true
			}
		}
	}
	return false
}
