package builtin

import (
	"slices"
	"sort"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/symbols"
)

// FunctionKind describes how a built-in function participates in a program.
type FunctionKind string

const (
	ScalarFunction   FunctionKind = "scalar"
	ReducerFunction  FunctionKind = "reducer"
	GroupingFunction FunctionKind = "grouping"
)

// FunctionInfo describes a built-in's callable form. Symbol.Arity is -1 for
// variadic functions. ParametersKnown distinguishes a zero-argument signature
// from missing parameter metadata. Result may be nil. Types can contain type
// variables. A reducer's collection type is not its callable parameter list.
type FunctionInfo struct {
	Symbol          ast.FunctionSym
	Kind            FunctionKind
	ParametersKnown bool
	Parameters      []ast.BaseTerm
	Result          ast.BaseTerm
}

// PredicateInfo describes a built-in predicate. RelationType may be nil.
type PredicateInfo struct {
	Symbol       ast.PredicateSym
	Mode         ast.Mode
	RelationType ast.BaseTerm
}

// LookupFunction describes a callable identity, allowing variadic lookup by
// actual argument count.
func LookupFunction(sym ast.FunctionSym) (FunctionInfo, bool) {
	tpe, ok := Functions[sym]
	if !ok {
		sym.Arity = -1
		tpe, ok = Functions[sym]
		if !ok {
			return FunctionInfo{}, false
		}
	}
	info := FunctionInfo{Symbol: sym, Kind: ScalarFunction}
	switch {
	case sym == symbols.GroupBy:
		info.Kind = GroupingFunction
	case IsReducerFunction(sym):
		info.Kind = ReducerFunction
	}
	if result, err := symbols.FunTypeResult(tpe); err == nil {
		info.Result = result.ApplySubstBase(ast.ConstSubstList{})
	}
	if sym.Arity == 0 {
		info.ParametersKnown = true
	} else if args, err := symbols.FunTypeArgs(tpe); err == nil &&
		sym.Arity == len(args) && info.Kind == ScalarFunction {
		info.ParametersKnown = true
		info.Parameters = make([]ast.BaseTerm, len(args))
		for i, arg := range args {
			info.Parameters[i] = arg.ApplySubstBase(ast.ConstSubstList{})
		}
	}
	return info, true
}

// LookupPredicate describes a built-in predicate of exactly the supplied arity.
func LookupPredicate(sym ast.PredicateSym) (PredicateInfo, bool) {
	mode, ok := Predicates[sym]
	if !ok {
		return PredicateInfo{}, false
	}
	info := PredicateInfo{Symbol: sym, Mode: slices.Clone(mode)}
	if tpe := symbols.BuiltinRelations[sym]; tpe != nil {
		info.RelationType = tpe.ApplySubstBase(ast.ConstSubstList{})
	}
	return info, true
}

// FunctionSymbols returns registered function identities in name and arity order.
func FunctionSymbols() []ast.FunctionSym {
	result := make([]ast.FunctionSym, 0, len(Functions))
	for sym := range Functions {
		result = append(result, sym)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Symbol != result[j].Symbol {
			return result[i].Symbol < result[j].Symbol
		}
		return result[i].Arity < result[j].Arity
	})
	return result
}

// PredicateSymbols returns registered predicate identities in name and arity order.
func PredicateSymbols() []ast.PredicateSym {
	result := make([]ast.PredicateSym, 0, len(Predicates))
	for sym := range Predicates {
		result = append(result, sym)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Symbol != result[j].Symbol {
			return result[i].Symbol < result[j].Symbol
		}
		return result[i].Arity < result[j].Arity
	})
	return result
}
