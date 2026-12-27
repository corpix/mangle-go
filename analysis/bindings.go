package analysis

import (
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/builtin"
	"codeberg.org/TauCeti/mangle-go/packages"
	"codeberg.org/TauCeti/mangle-go/parse"
	"codeberg.org/TauCeti/mangle-go/source"
)

// ResolutionStatus describes the outcome of resolving one source occurrence.
type ResolutionStatus string

const (
	Resolved     ResolutionStatus = "resolved"
	Unresolved   ResolutionStatus = "unresolved"
	Ambiguous    ResolutionStatus = "ambiguous"
	Inaccessible ResolutionStatus = "inaccessible"
)

// VariableIdentity identifies a variable within one rule or declaration.
// Named variables with the same scope and name are equal. Each wildcard uses
// its own occurrence ID, including wildcards in temporal syntax.
type VariableIdentity struct {
	Document int
	Scope    int
	Name     string
	Wildcard int
}

// PredicateSources records source locations before package rewriting or rule
// normalization. Heads contains facts and rule heads. A non-host predicate
// with heads and no explicit declaration is implicitly declared.
type PredicateSources struct {
	Declarations []OccurrenceRef
	Heads        []OccurrenceRef
	Host         bool
}

// Binding associates a source occurrence with a semantic identity, when
// available. Kind gives the original source role. Predicate also identifies
// built-in predicates, distinguished by Builtin. PackageTargets lists source
// directives in a resolved package. Predicate targets are in StaticResult.Predicates.
type Binding struct {
	Origin         OccurrenceRef
	Kind           parse.OccurrenceKind
	Status         ResolutionStatus
	Predicate      *ast.PredicateSym
	Function       *ast.FunctionSym
	Variable       *VariableIdentity
	Package        string
	PackageTargets []OccurrenceRef
	Builtin        bool
}

func (a *staticAnalysis) resolve(extra map[ast.PredicateSym]ast.Decl) {
	declared := make(map[ast.PredicateSym]ast.Decl)
	for i, doc := range a.docs {
		resolver := a.resolvers[a.inputs[i].pkg]
		if resolver == nil {
			continue
		}
		for _, c := range doc.Constructs {
			if c.Valid && doc.Occurrences[c.Occurrence-1].Kind == parse.Declaration {
				declared[resolver.Definition(c.Decl.DeclaredAtom.Predicate)] = *c.Decl
			}
		}
	}
	for i, doc := range a.docs {
		pkg := a.inputs[i].pkg
		resolver := a.resolvers[pkg]
		for _, occ := range doc.Occurrences {
			if occ.Name == nil || occ.ID == occ.Construct && (occ.Kind == parse.Declaration || occ.Kind == parse.Rule || occ.Kind == parse.Fact) {
				continue
			}
			binding := Binding{Origin: a.origin(i, occ, true), Kind: occ.Kind, Status: Unresolved}
			switch occ.Kind {
			case parse.PackageName, parse.ImportName:
				binding.Package = doc.Text[occ.Name.Start:occ.Name.End]
				if occ.Value != nil {
					binding.PackageTargets = a.packages[binding.Package]
					if len(binding.PackageTargets) != 0 {
						binding.Status = Resolved
					}
				}
			case parse.Variable:
				if v, ok := occ.Value.(ast.Variable); ok {
					binding.Status = Resolved
					binding.Variable = &VariableIdentity{Document: i, Scope: occ.Construct, Name: v.Symbol}
					if v.Symbol == "_" {
						binding.Variable.Wildcard = occ.ID
					}
				}
			case parse.Function:
				if fn, ok := occ.Value.(ast.ApplyFn); ok {
					sym := fn.Function
					binding.Function = &sym
					if info, found := builtin.LookupFunction(sym); found {
						binding.Function = &info.Symbol
						binding.Status, binding.Builtin = Resolved, true
					}
				}
			case parse.DeclaredPredicate, parse.HeadPredicate, parse.Predicate, parse.Bound, parse.Inclusion:
				a.bindPredicate(&binding, occ, pkg, resolver, declared, extra)
				if !a.incomplete && occ.Kind == parse.Bound && binding.Predicate != nil && binding.Status == Inaccessible {
					var related []source.Location
					for _, ref := range a.result.Predicates[*binding.Predicate].Declarations {
						related = append(related, ref.Location)
					}
					a.add("analysis.visibility", source.Error, "predicate bound is not visible from this package", &binding.Origin.Location, related...)
				}
			default:
				continue
			}
			a.result.Bindings = append(a.result.Bindings, binding)
		}
	}
}

func (a *staticAnalysis) bindPredicate(binding *Binding, occ parse.Occurrence, pkg string, resolver *packages.Resolver, declared, extra map[ast.PredicateSym]ast.Decl) {
	if resolver == nil {
		return
	}
	var sym ast.PredicateSym
	switch value := occ.Value.(type) {
	case ast.Atom:
		sym = value.Predicate
	case ast.Constant:
		var ok bool
		sym, ok = packages.BoundReference(value)
		if !ok {
			return
		}
	default:
		return
	}
	binding.Predicate = &sym
	switch occ.Kind {
	case parse.DeclaredPredicate, parse.HeadPredicate:
		sym = resolver.Definition(sym)
	case parse.Inclusion:
		// Inclusion atoms already use the written identity in desugaring.
	default:
		var err error
		sym, err = resolver.Reference(sym)
		if err != nil {
			binding.Status = Inaccessible
			return
		}
	}
	info := a.result.Predicates[sym]
	if len(info.Declarations) > 1 {
		binding.Status = Ambiguous
		return
	}
	if len(info.Declarations) != 0 || len(info.Heads) != 0 {
		binding.Status = Resolved
		if decl, exists := declared[sym]; exists && occ.Kind != parse.DeclaredPredicate && occ.Kind != parse.HeadPredicate {
			decl.DeclaredAtom.Predicate = sym
			if !predicateVisible(pkg, decl) {
				binding.Status = Inaccessible
			}
		}
		return
	}
	if _, found := extra[sym]; found {
		binding.Status = Resolved
		return
	}
	if _, found := builtin.Predicates[sym]; found {
		binding.Status, binding.Builtin = Resolved, true
	}
}
