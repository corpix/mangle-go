package analysis

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/packages"
	"codeberg.org/TauCeti/mangle-go/parse"
	"codeberg.org/TauCeti/mangle-go/source"
	"codeberg.org/TauCeti/mangle-go/symbols"
)

// StaticOptions configures static checks. ExtraPredicates supplies declarative
// host metadata without source locations. No host code is called.
type StaticOptions struct {
	ExtraPredicates map[ast.PredicateSym]ast.Decl
	SkipBounds      bool
}

// BoundsStatus reports how far static bounds checking got. Complete means the
// upstream type/bounds checker ran, possibly reporting a mismatch. It does
// not cover runtime value checks, inclusion constraints, or evaluation.
type BoundsStatus string

const (
	BoundsComplete      BoundsStatus = "complete"
	BoundsIndeterminate BoundsStatus = "indeterminate"
	BoundsSkipped       BoundsStatus = "skipped"
)

// OccurrenceRef identifies an occurrence in one of the input documents.
type OccurrenceRef struct {
	Document   int
	Occurrence int
	Location   source.Location
}

// StaticClause pairs an original construct with its rewritten AST. The nested
// AST may share read-only values with the input document.
type StaticClause struct {
	Origin OccurrenceRef
	Clause ast.Clause
}

// StaticResult contains diagnostics, resolved names, and available static AST
// information. Facts in Clauses retain unevaluated expressions.
type StaticResult struct {
	Diagnostics []source.Diagnostic
	Bindings    []Binding
	Predicates  map[ast.PredicateSym]PredicateSources
	Decls       map[ast.PredicateSym]*ast.Decl
	Clauses     []StaticClause
	Bounds      BoundsStatus
}

type staticDecl struct {
	decl   ast.Decl
	origin OccurrenceRef
}

type staticInput struct {
	pkg  string
	unit parse.SourceUnit
}

type staticAnalysis struct {
	docs       []parse.Document
	inputs     []staticInput
	resolvers  map[string]*packages.Resolver
	packages   map[string][]OccurrenceRef
	result     StaticResult
	incomplete bool
}

// AnalyzeStatic analyzes a program assembled from ParseDocument results. It
// never evaluates fact expressions or rules. It does not mutate documents or
// host declarations. Results can share unchanged AST subtrees with inputs;
// treat both inputs and results as read-only.
//
// Names from available validated constructs are indexed on incomplete input.
// Program-wide semantic checks are skipped when syntax or declaration errors
// would make those checks unreliable.
func AnalyzeStatic(docs []parse.Document, options StaticOptions) StaticResult {
	a := staticAnalysis{
		docs: docs, inputs: make([]staticInput, len(docs)), resolvers: make(map[string]*packages.Resolver),
		packages: make(map[string][]OccurrenceRef),
		result:   StaticResult{Predicates: make(map[ast.PredicateSym]PredicateSources), Bounds: BoundsSkipped},
	}
	a.loadPackages()
	decls, clauses := a.rewrite()
	a.result.Clauses = clauses
	extra := maps.Clone(options.ExtraPredicates)
	for sym := range extra {
		info := a.result.Predicates[sym]
		info.Host = true
		a.result.Predicates[sym] = info
	}
	before := len(a.result.Diagnostics)
	a.resolve(extra)
	if len(a.result.Diagnostics) > before {
		a.incomplete = true
	}
	if a.incomplete {
		a.add("analysis.incomplete", source.Info, "program-wide checks skipped because source or package information is incomplete", nil)
		return a.result
	}
	a.validate(decls, clauses, extra, options.SkipBounds)
	return a.result
}

func (a *staticAnalysis) origin(doc int, occ parse.Occurrence, name bool) OccurrenceRef {
	span := occ.Range
	if name && occ.Name != nil {
		span = *occ.Name
	}
	return OccurrenceRef{
		Document: doc, Occurrence: occ.ID,
		Location: source.Location{Source: a.docs[doc].Source, Range: span},
	}
}

func (a *staticAnalysis) add(code string, severity source.Severity, message string, loc *source.Location, related ...source.Location) {
	a.result.Diagnostics = append(a.result.Diagnostics, source.Diagnostic{
		Code: code, Severity: severity, Message: message, Location: loc, Related: related,
	})
}

func (a *staticAnalysis) loadPackages() {
	pkgs := make(map[string]*packages.Package)
	var packageOrder []string
	for i, doc := range a.docs {
		if len(doc.Diagnostics) != 0 {
			a.incomplete = true
			a.result.Diagnostics = append(a.result.Diagnostics, doc.Diagnostics...)
		}
		input := &a.inputs[i]
		for _, c := range doc.Constructs {
			if !c.Valid {
				a.incomplete = true
				continue
			}
			if c.Decl != nil {
				input.unit.Decls = append(input.unit.Decls, *c.Decl)
			} else if c.Clause != nil {
				input.unit.Clauses = append(input.unit.Clauses, *c.Clause)
			}
		}
		pkg, err := packages.Extract(input.unit)
		if err != nil {
			a.add("analysis.package", source.Error, err.Error(), nil)
			a.incomplete = true
			continue
		}
		input.pkg = pkg.Name
		if existing := pkgs[pkg.Name]; existing != nil {
			_ = existing.Merge(pkg)
		} else {
			packageOrder = append(packageOrder, pkg.Name)
			pkgs[pkg.Name] = &pkg
		}
		for _, c := range doc.Constructs {
			occ := doc.Occurrences[c.Occurrence-1]
			if c.Valid && occ.Kind == parse.PackageName {
				a.packages[pkg.Name] = append(a.packages[pkg.Name], a.origin(i, occ, true))
			}
		}
	}
	for _, name := range packageOrder {
		resolver, err := pkgs[name].Resolver()
		if err != nil {
			a.add("analysis.package", source.Error, err.Error(), a.selfImportLocation(name))
			a.incomplete = true
			continue
		}
		a.resolvers[name] = resolver
	}
}

func (a *staticAnalysis) selfImportLocation(name string) *source.Location {
	for i, doc := range a.docs {
		if a.inputs[i].pkg != name {
			continue
		}
		for _, c := range doc.Constructs {
			occ := doc.Occurrences[c.Occurrence-1]
			if c.Valid && occ.Kind == parse.ImportName && occ.Name != nil && doc.Text[occ.Name.Start:occ.Name.End] == name {
				loc := a.origin(i, occ, true).Location
				return &loc
			}
		}
	}
	return nil
}

func (a *staticAnalysis) rewrite() ([]staticDecl, []StaticClause) {
	var decls []staticDecl
	var clauses []StaticClause
	for i, doc := range a.docs {
		resolver := a.resolvers[a.inputs[i].pkg]
		if resolver == nil {
			continue
		}
		for _, c := range doc.Constructs {
			if !c.Valid {
				continue
			}
			occ := doc.Occurrences[c.Occurrence-1]
			origin := a.origin(i, occ, false)
			var err error
			switch occ.Kind {
			case parse.Declaration:
				sym := resolver.Definition(c.Decl.DeclaredAtom.Predicate)
				info := a.result.Predicates[sym]
				info.Declarations = append(info.Declarations, a.origin(i, occ, true))
				a.result.Predicates[sym] = info
				var rewritten ast.Decl
				rewritten, err = resolver.RewriteDecl(*c.Decl)
				if err == nil {
					decls = append(decls, staticDecl{decl: rewritten, origin: origin})
				}
			case parse.Fact, parse.Rule:
				sym := resolver.Definition(c.Clause.Head.Predicate)
				info := a.result.Predicates[sym]
				info.Heads = append(info.Heads, a.origin(i, occ, true))
				a.result.Predicates[sym] = info
				var rewritten ast.Clause
				rewritten, err = resolver.RewriteClause(*c.Clause)
				if err == nil {
					clauses = append(clauses, StaticClause{Origin: origin, Clause: rewritten})
				}
			}
			if err != nil {
				a.add("analysis.package", source.Error, err.Error(), &origin.Location)
				a.incomplete = true
			}
		}
	}
	return decls, clauses
}

func (a *staticAnalysis) validate(decls []staticDecl, clauses []StaticClause, extra map[ast.PredicateSym]ast.Decl, skipBounds bool) {
	rawDecls := make([]ast.Decl, 0, len(decls))
	rawClauses := make([]ast.Clause, 0, len(clauses))
	declOrigins := make(map[ast.PredicateSym]source.Location)
	for _, entry := range decls {
		rawDecls = append(rawDecls, entry.decl)
		pred := entry.decl.DeclaredAtom.Predicate
		if _, ok := declOrigins[pred]; !ok {
			declOrigins[pred] = entry.origin.Location
		}
	}
	for _, entry := range clauses {
		rawClauses = append(rawClauses, entry.Clause)
	}
	for _, sym := range sortedPredicates(extra) {
		decl := extra[sym]
		if sym != decl.DeclaredAtom.Predicate || sym.Arity != len(decl.DeclaredAtom.Args) {
			a.add("analysis.declaration", source.Error, fmt.Sprintf("host declaration does not match %v", sym), nil)
			return
		}
	}
	analyzer, index, err := newAnalyzer(extra, rawDecls, NoBoundsChecking)
	if err != nil {
		entry := decls[index]
		var related []source.Location
		if prior := declOrigins[entry.decl.DeclaredAtom.Predicate]; prior != entry.origin.Location {
			related = append(related, prior)
		}
		a.add("analysis.declaration", source.Error, err.Error(), &entry.origin.Location, related...)
		return
	}
	if index, err = analyzer.ensureDecl(rawClauses); err != nil {
		a.add("analysis.declaration", source.Error, err.Error(), &clauses[index].Origin.Location)
		return
	}
	prepared, invalid, err := analyzer.prepareDeclarations(func(sym ast.PredicateSym, err error) {
		var loc *source.Location
		if span, ok := declOrigins[sym]; ok {
			loc = &span
		}
		a.add("analysis.declaration", source.Error, err.Error(), loc)
	})
	if err != nil {
		a.add("analysis.declaration_bounds", source.Error, err.Error(), nil)
	}
	if invalid || err != nil {
		return
	}
	a.result.Decls = prepared
	a.validateClauses(analyzer, clauses, skipBounds)
}

func (a *staticAnalysis) validateClauses(analyzer *Analyzer, clauses []StaticClause, skipBounds bool) {
	info := ProgramInfo{
		Decls: a.result.Decls, EdbPredicates: make(map[ast.PredicateSym]struct{}),
		IdbPredicates: make(map[ast.PredicateSym]struct{}),
	}
	rules := make(map[ast.PredicateSym][]ast.Clause)
	valid := true
	for i, entry := range clauses {
		clause := rewriteForAnalysis(info.Decls, entry.Clause)
		a.result.Clauses[i].Clause = clause
		if err := analyzer.checkStaticClause(clause); err != nil {
			a.add("analysis.rule", source.Error, err.Error(), &entry.Origin.Location)
			valid = false
			continue
		}
		if clause.Premises == nil {
			info.InitialFacts = append(info.InitialFacts, clause.Head)
			info.EdbPredicates[clause.Head.Predicate] = struct{}{}
		} else {
			info.Rules = append(info.Rules, clause)
			rules[clause.Head.Predicate] = append(rules[clause.Head.Predicate], clause)
			info.IdbPredicates[clause.Head.Predicate] = struct{}{}
		}
	}
	for sym := range info.IdbPredicates {
		delete(info.EdbPredicates, sym)
	}
	if !valid {
		a.add("analysis.incomplete", source.Info, "program-wide bounds and recursion checks skipped because some clauses are invalid", nil)
		return
	}
	stratification := Program{EdbPredicates: info.EdbPredicates, IdbPredicates: info.IdbPredicates, Rules: info.Rules}
	if _, _, err := stratify(stratification, true); err != nil {
		a.add("analysis.stratification", source.Error, err.Error(), nil)
	}
	for _, warning := range CheckTemporalRecursion(&info) {
		severity := source.Warning
		if warning.Severity == SeverityCritical {
			severity = source.Error
		}
		a.add("analysis.temporal_recursion", severity, warning.String(), nil)
	}
	if !skipBounds {
		a.checkStaticBounds(analyzer, &info, rules)
	}
}

func (a *Analyzer) checkStaticClause(clause ast.Clause) error {
	if err := a.checkRule(clause, true); err != nil {
		return err
	}
	for _, arg := range clause.Head.Args {
		if err := a.checkExprArity(arg); err != nil {
			return err
		}
	}
	// The execution-oriented checks skip wrapped premises when checking
	// predicate identity and function arity.
	for _, premise := range clause.Premises {
		temporal, ok := premise.(ast.TemporalLiteral)
		if !ok {
			continue
		}
		one := clause
		one.Premises = []ast.Term{temporal.Literal}
		if err := a.checkPredicates(one); err != nil {
			return err
		}
		if err := a.checkVisibility(one); err != nil {
			return err
		}
		one.Transform = nil
		if err := a.checkFunctions(one); err != nil {
			return err
		}
	}
	return nil
}

func (a *staticAnalysis) checkStaticBounds(analyzer *Analyzer, info *ProgramInfo, rules map[ast.PredicateSym][]ast.Clause) {
	nameTrie := collectNames(analyzer.extraPredicates, info.Decls)
	for _, entry := range a.result.Clauses {
		if entry.Clause.Premises != nil {
			continue
		}
		for _, arg := range entry.Clause.Head.Args {
			if !knownFactBound(boundOfArg(arg, nil, nameTrie)) {
				a.result.Bounds = BoundsIndeterminate
				a.add("analysis.bounds_indeterminate", source.Info, "cannot infer a fact argument bound without evaluation or more type information", &entry.Origin.Location)
				break
			}
		}
	}
	if a.result.Bounds == BoundsIndeterminate {
		return
	}
	a.result.Bounds = BoundsComplete
	checker, err := newBoundsAnalyzer(info, nameTrie, info.InitialFacts, rules)
	if err != nil {
		a.result.Bounds = BoundsIndeterminate
		a.add("analysis.bounds_indeterminate", source.Info, err.Error(), nil)
		return
	}
	check := maps.Clone(info.IdbPredicates)
	maps.Copy(check, info.EdbPredicates)
	for _, pred := range sortedPredicates(check) {
		if err := checker.inferAndCheckBounds(pred); err != nil {
			a.add("analysis.bounds", source.Error, err.Error(), nil)
		}
	}
}

func knownFactBound(tpe ast.BaseTerm) bool {
	if _, variable := tpe.(ast.Variable); variable {
		return false
	}
	if tpe == nil || tpe.Equals(ast.AnyBound) || tpe.Equals(symbols.EmptyType) {
		return false
	}
	if fn, ok := tpe.(ast.ApplyFn); ok {
		for _, arg := range fn.Args {
			if !knownFactBound(arg) {
				return false
			}
		}
	}
	return true
}

func sortedPredicates[V any](entries map[ast.PredicateSym]V) []ast.PredicateSym {
	return slices.SortedFunc(maps.Keys(entries), func(a, b ast.PredicateSym) int {
		if order := strings.Compare(a.Symbol, b.Symbol); order != 0 {
			return order
		}
		if a.Arity < b.Arity {
			return -1
		}
		if a.Arity > b.Arity {
			return 1
		}
		return 0
	})
}
