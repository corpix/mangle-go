package builtin_test

import (
	"testing"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/builtin"
	"codeberg.org/TauCeti/mangle-go/symbols"
)

func TestRegistryIntrospection(t *testing.T) {
	functions := builtin.FunctionSymbols()
	if len(functions) != len(builtin.Functions) {
		t.Fatal("function enumeration differs from registry")
	}
	for _, sym := range functions {
		t.Run(sym.Symbol, func(t *testing.T) {
			info, ok := builtin.LookupFunction(sym)
			if !ok || info.Symbol != sym {
				t.Fatalf("lookup %v: %+v", sym, info)
			}
			if info.ParametersKnown && len(info.Parameters) != sym.Arity {
				t.Fatalf("callable arity disagrees with metadata: %+v", info)
			}
			if builtin.IsReducerFunction(sym) != (info.Kind == builtin.ReducerFunction) {
				t.Fatalf("wrong reducer classification: %+v", info)
			}
		})
	}
	predicates := builtin.PredicateSymbols()
	if len(predicates) != len(builtin.Predicates) {
		t.Fatal("predicate enumeration differs from registry")
	}
	for _, sym := range predicates {
		info, ok := builtin.LookupPredicate(sym)
		if !ok || info.Symbol != sym || len(info.Mode) != sym.Arity {
			t.Fatalf("bad predicate metadata for %v: %+v", sym, info)
		}
		for i, mode := range info.Mode {
			if mode != builtin.Predicates[sym][i] {
				t.Fatalf("bad mode for %v: %+v", sym, info)
			}
		}
	}
}

func TestPartialFunctionMetadata(t *testing.T) {
	for _, sym := range []ast.FunctionSym{symbols.Plus, symbols.GroupBy} {
		info, ok := builtin.LookupFunction(ast.FunctionSym{Symbol: sym.Symbol, Arity: 3})
		if !ok || info.Symbol != sym || info.ParametersKnown || info.Result != nil {
			t.Fatalf("unexpected information for %v: %+v", sym, info)
		}
		metadata, _ := builtin.GetBuiltinFunctionType(sym)
		if _, err := symbols.FunTypeArgs(metadata); err == nil {
			t.Fatalf("accepted placeholder as signature for %v", sym)
		}
		if _, err := symbols.FunTypeResult(metadata); err == nil {
			t.Fatalf("accepted placeholder as result type for %v", sym)
		}
	}
	info, _ := builtin.LookupFunction(symbols.StringReplace)
	if !info.ParametersKnown || info.Result != ast.StringBound || len(info.Parameters) != 4 ||
		info.Parameters[2] != ast.StringBound || info.Parameters[3] != ast.NumberBound {
		t.Fatalf("wrong replacement signature: %+v", info)
	}
	count, _ := builtin.LookupFunction(symbols.Count)
	if !count.ParametersKnown || len(count.Parameters) != 0 || count.Result != ast.NumberBound {
		t.Fatalf("wrong count signature: %+v", count)
	}
	if groupBy, _ := builtin.LookupFunction(symbols.GroupBy); groupBy.Kind != builtin.GroupingFunction {
		t.Fatalf("wrong grouping classification: %+v", groupBy)
	}
}
