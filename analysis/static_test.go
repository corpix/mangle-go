package analysis_test

import (
	"fmt"
	"strings"
	"testing"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/builtin"
	"codeberg.org/TauCeti/mangle-go/parse"
	"codeberg.org/TauCeti/mangle-go/source"
)

func TestStaticAnalysisDoesNotEvaluateFacts(t *testing.T) {
	const text = "Decl p(X) bound [/number]. p(fn:div(1,0))."
	doc := parse.ParseDocument("mem://example", text)
	result := analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{})
	if len(result.Diagnostics) != 0 || result.Bounds != analysis.BoundsComplete || len(result.Clauses) != 1 {
		t.Fatalf("unexpected static result: %+v", result)
	}
	if _, ok := result.Clauses[0].Clause.Head.Args[0].(ast.ApplyFn); !ok {
		t.Fatal("static result replaced the source expression")
	}
	unit, err := parse.Unit(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := analysis.AnalyzeOneUnit(unit, nil); err == nil {
		t.Fatal("execution-oriented analysis unexpectedly returned a constant")
	}
}

func TestStaticOwnershipAndSourceBindings(t *testing.T) {
	docs := []parse.Document{
		parse.ParseDocument("a.mg", `Package lib! Decl item(X) bound [/number]. Decl item(X,Y).
item(1). item(1,2). Decl bounded(X) bound ["item"].`),
		parse.ParseDocument("b.mg", `Package app! Use lib! out(X,Y) :- lib.item(X), lib.item(X,Y), host(X).
same(X,Y) :- lib.item(X) |> let Y = fn:plus(X,1).`),
	}
	host := ast.PredicateSym{Symbol: "host", Arity: 1}
	extra := map[ast.PredicateSym]ast.Decl{host: ast.NewSyntheticDeclFromSym(host)}
	for range 2 {
		res := analysis.AnalyzeStatic(docs, analysis.StaticOptions{ExtraPredicates: extra, SkipBounds: true})
		if len(res.Diagnostics) != 0 || len(res.Clauses) != 4 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if info := res.Predicates[host]; !info.Host || len(info.Declarations) != 0 || len(info.Heads) != 0 {
			t.Fatalf("host has fabricated source: %+v", info)
		}
		libOne := ast.PredicateSym{Symbol: "lib.item", Arity: 1}
		libTwo := ast.PredicateSym{Symbol: "lib.item", Arity: 2}
		var bound, qualifiedOne, qualifiedTwo, hostReference, builtIn, importResolved bool
		var x []analysis.VariableIdentity
		var y []analysis.VariableIdentity
		for _, b := range res.Bindings {
			origin := b.Origin
			document := docs[origin.Document]
			span := origin.Location.Range
			spelling := document.Text[span.Start:span.End]
			if b.Status != analysis.Resolved {
				t.Fatalf("unresolved occurrence %q: %+v", spelling, b)
			}
			switch {
			case b.Kind == parse.Bound:
				bound = spelling == "item" && *b.Predicate == libOne
			case b.Kind == parse.Predicate && spelling == "lib.item":
				qualifiedOne = qualifiedOne || *b.Predicate == libOne
				qualifiedTwo = qualifiedTwo || *b.Predicate == libTwo
			case b.Kind == parse.Predicate && spelling == "host":
				hostReference = *b.Predicate == host
			case b.Kind == parse.Function:
				builtIn = b.Builtin && b.Function.Arity == -1 && spelling == "fn:plus"
			case b.Kind == parse.ImportName:
				importResolved = len(b.PackageTargets) == 1 && b.PackageTargets[0].Document == 0
			case b.Variable != nil && origin.Document == 1:
				if b.Variable.Name == "X" {
					x = append(x, *b.Variable)
				} else if b.Variable.Name == "Y" {
					y = append(y, *b.Variable)
				}
			}
		}
		if !bound || !qualifiedOne || !qualifiedTwo || !hostReference || !builtIn || !importResolved {
			t.Fatalf("missing source bindings: %+v", res.Bindings)
		}
		if len(x) != 7 || x[0] != x[3] || x[0] == x[4] || x[4] != x[6] ||
			len(y) != 4 || y[0] != y[1] || y[2] != y[3] || y[0] == y[2] {
			t.Fatalf("variable identities did not follow rule scope: X=%v Y=%v", x, y)
		}
		for _, pred := range []ast.PredicateSym{libOne, libTwo} {
			info := res.Predicates[pred]
			if len(info.Heads) != 1 || len(info.Declarations) != 1 || info.Heads[0].Document != 0 {
				t.Fatalf("wrong definition provenance for %v: %+v", pred, info)
			}
		}
		out := ast.PredicateSym{Symbol: "app.out", Arity: 2}
		if info := res.Predicates[out]; len(info.Declarations) != 0 || len(info.Heads) != 1 || !res.Decls[out].IsSynthetic() {
			t.Fatalf("wrong implicit declaration provenance: %+v", info)
		}
	}
	originalBound := docs[0].Constructs[5].Decl.Bounds[0].Bounds[0]
	if originalBound != ast.String("item") || len(extra) != 1 {
		t.Fatalf("analysis mutated inputs: bound=%v host=%v", originalBound, extra)
	}
}

func TestStaticDiagnosticAttribution(t *testing.T) {
	cases := []struct {
		name, text, code, message string
		location                  string
		bounds                    analysis.BoundsStatus
	}{
		{"declaration", "Decl p(X) bound [/number,/string].", "analysis.declaration", "bounds", "Decl p(X) bound [/number,/string].", analysis.BoundsSkipped},
		{"duplicate", "Decl p(X).\nDecl p(Y).", "analysis.declaration", "more than once", "Decl p(Y).", analysis.BoundsSkipped},
		{"import", "Package p! Use p! local(1).", "analysis.package", "same as current package", "p", analysis.BoundsSkipped},
		{"missing import", "Package a! p(X) :- b.q(X).", "analysis.package", "'Use'", "p(X) :- b.q(X).", analysis.BoundsSkipped},
		{"arity", "p(1). r(X) :- p(X,Y).", "analysis.rule", "available arities", "r(X) :- p(X,Y).", analysis.BoundsSkipped},
		{"mode", `Decl p(X) descr [mode("+")]. q() :- p(X).`, "analysis.rule", "bound variable", "q() :- p(X).", analysis.BoundsSkipped},
		{"bad mode declaration", `Decl p(X) descr [mode("+","-")].`, "analysis.declaration", "does not match the arity", `Decl p(X) descr [mode("+","-")].`, analysis.BoundsSkipped},
		{"fact function", "p(fn:no_such_function(1)).", "analysis.rule", "unknown function", "p(fn:no_such_function(1)).", analysis.BoundsSkipped},
		{"bounds", `Decl p(X) bound [/number]. p("text").`, "analysis.bounds", "does not conform", "", analysis.BoundsComplete},
		{"overloaded bounds", `Decl p(X) bound [/number]. Decl p(X,Y). p("text"). p(1,2).`, "analysis.bounds", "does not conform", "", analysis.BoundsComplete},
		{"indeterminate", `Decl p(X) bound [/number]. p(fn:struct:get({/x: 1}, /missing)).`, "analysis.bounds_indeterminate", "cannot infer", `p(fn:struct:get({/x: 1}, /missing)).`, analysis.BoundsIndeterminate},
		{"stratification", "p() :- !q(). q() :- !p().", "analysis.stratification", "cannot be stratified", "", analysis.BoundsComplete},
		{"temporal recursion", "Decl p(X) temporal. p(X) @[T] :- p(X) @[T].", "analysis.temporal_recursion", "self-recursive", "", analysis.BoundsComplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := parse.ParseDocument("file", tc.text)
			res := analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{})
			if tc.bounds != res.Bounds {
				t.Fatalf("bounds %q, want %q: %+v", res.Bounds, tc.bounds, res.Diagnostics)
			}
			for _, diagnostic := range res.Diagnostics {
				if diagnostic.Code != tc.code {
					continue
				}
				if !strings.Contains(diagnostic.Message, tc.message) {
					t.Fatalf("unexpected message: %s", diagnostic.Message)
				}
				if tc.location == "" {
					if diagnostic.Location != nil {
						t.Fatalf("fabricated a source span: %+v", diagnostic.Location)
					}
				} else {
					loc := diagnostic.Location
					if loc == nil || loc.Source != "file" || tc.text[loc.Range.Start:loc.Range.End] != tc.location {
						t.Fatalf("wrong diagnostic location: %+v", loc)
					}
				}
				if tc.name == "duplicate" && len(diagnostic.Related) != 1 {
					t.Fatalf("missing related declaration: %+v", diagnostic)
				}
				return
			}
			t.Fatalf("missing %s: %+v", tc.code, res.Diagnostics)
		})
	}
}

func TestStaticResolutionWithErrors(t *testing.T) {
	docs := []parse.Document{
		parse.ParseDocument("library", "Package lib! Decl hidden(X) descr [private()]. hidden(1)."),
		parse.ParseDocument("app", "Package app! Use lib! out(X) :- lib.hidden(X), missing(X)."),
		parse.ParseDocument("broken", "p() :- fn:\nlater()."),
		parse.ParseDocument("ambiguous", "Decl d(X). Decl d(Y). d(1)."),
	}
	result := analysis.AnalyzeStatic(docs, analysis.StaticOptions{})
	var inaccessible, unresolved, ambiguous bool
	for _, b := range result.Bindings {
		if b.Predicate == nil {
			continue
		}
		switch b.Predicate.Symbol {
		case "lib.hidden":
			inaccessible = inaccessible || b.Status == analysis.Inaccessible
		case "missing":
			unresolved = b.Status == analysis.Unresolved
		case "d":
			ambiguous = b.Status == analysis.Ambiguous
		}
	}
	if !inaccessible || !unresolved || !ambiguous || result.Bounds != analysis.BoundsSkipped {
		t.Fatalf("unexpected partial analysis: %+v", result)
	}
}

func TestStaticTemporalAndWildcardScopes(t *testing.T) {
	doc := parse.ParseDocument("timeline", `Package t!
Decl tick(X) temporal. tick(1) @[2024-01-01].
read(X) :- tick(X) @[T].
twice() :- tick(_) @[T], tick(_) @[T].`)
	res := analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{SkipBounds: true})
	if len(res.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", res.Diagnostics)
	}
	var times, wildcards []analysis.VariableIdentity
	var temporalRefs int
	for _, b := range res.Bindings {
		if b.Kind == parse.Predicate && b.Predicate != nil && b.Predicate.Symbol == "t.tick" && b.Status == analysis.Resolved {
			temporalRefs++
		}
		if b.Variable != nil {
			switch b.Variable.Name {
			case "T":
				times = append(times, *b.Variable)
			case "_":
				wildcards = append(wildcards, *b.Variable)
			}
		}
	}
	if temporalRefs != 3 || len(times) != 3 || times[0] == times[1] || times[1] != times[2] ||
		len(wildcards) != 2 || wildcards[0] == wildcards[1] {
		t.Fatalf("wrong temporal or wildcard bindings: %d %v %v", temporalRefs, times, wildcards)
	}
}

func TestConcurrentStaticAnalysis(t *testing.T) {
	docs := []parse.Document{parse.ParseDocument("parallel", `Package pkg! Decl p(X). p(2). q(X) :- p(X).`)}
	for i := range 12 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			result := analysis.AnalyzeStatic(docs, analysis.StaticOptions{})
			if len(result.Diagnostics) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", result.Diagnostics)
			}
		})
	}
}

func ExampleAnalyzeStatic() {
	input := parse.ParseDocument("example.mg", "Package demo! Decl n(X) bound [/number]. n(fn:div(1,0)).")
	result := analysis.AnalyzeStatic([]parse.Document{input}, analysis.StaticOptions{})
	fmt.Println(result.Clauses[0].Clause.Head.Predicate.Symbol, result.Bounds)
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Severity == source.Error {
			fmt.Println(diagnostic.Code)
		}
	}
	info, _ := builtin.LookupFunction(ast.FunctionSym{Symbol: "fn:div", Arity: 2})
	fmt.Println(info.Symbol.Symbol, info.Kind)
	// Output:
	// demo.n complete
	// fn:div scalar
}

func FuzzStaticAnalysis(f *testing.F) {
	for _, input := range []string{
		"Package lib! Decl p(X). p(2).",
		"Decl p(X) descr [mode(\"+\",\"-\")]. q(X) :- p(X).",
		"p(fn:div(1,0)).", "p() :- !q(). q() :- !p().",
		"Decl p(X) temporal. p(X) @[T] :- p(X) @[T].",
	} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 1024 {
			t.Skip()
		}
		doc := parse.ParseDocument("fuzz", input)
		_ = analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{})
	})
}

func TestStaticOriginAfterNormalization(t *testing.T) {
	doc := parse.ParseDocument("one.mg", "Package lib! q(2). out(X) :- X != 0, q(X).")
	result := analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{})
	if len(result.Diagnostics) != 0 || len(result.Clauses) != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
	out := result.Clauses[1]
	if p, ok := out.Clause.Premises[0].(ast.Atom); !ok || p.Predicate.Symbol != "lib.q" {
		t.Fatalf("expected a qualified premise reordered before the inequality: %v", out.Clause)
	}
	for _, b := range result.Bindings {
		if b.Kind == parse.Predicate && b.Predicate != nil && b.Predicate.Symbol == "lib.q" {
			span := b.Origin.Location.Range
			if span.Start != strings.LastIndex(doc.Text, "q") || doc.Text[span.Start:span.End] != "q" {
				t.Fatalf("rewritten premise lost original spelling or position: %+v", b)
			}
			original := doc.Constructs[2].Clause
			if _, ok := original.Premises[0].(ast.Ineq); !ok ||
				original.Premises[1].(ast.Atom).Predicate.Symbol != "q" {
				t.Fatalf("source AST was mutated: %v", original)
			}
			return
		}
	}
	t.Fatal("no qualified binding tied to source")
}

func TestStaticKeepsHostMapOnOverride(t *testing.T) {
	key := ast.PredicateSym{Symbol: "host", Arity: 1}
	extra := map[ast.PredicateSym]ast.Decl{key: ast.NewSyntheticDeclFromSym(key)}
	doc := parse.ParseDocument("override.mg", "Decl host(X). host(1).")
	result := analysis.AnalyzeStatic([]parse.Document{doc}, analysis.StaticOptions{ExtraPredicates: extra})
	if len(result.Diagnostics) != 0 || len(extra) != 1 || !extra[key].IsSynthetic() {
		t.Fatalf("source override changed host input or failed: %+v, %v", result.Diagnostics, extra)
	}
}

func TestStaticHostModes(t *testing.T) {
	key := ast.PredicateSym{Symbol: "host", Arity: 1}
	decl, err := ast.NewDecl(ast.NewAtom("host", ast.Variable{Symbol: "X"}), []ast.Atom{
		ast.NewAtom(ast.DescrExternal), ast.NewAtom(ast.DescrMode, ast.String(ast.InputString)),
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := parse.ParseDocument("host-call.mg", "q() :- host(X).")
	options := analysis.StaticOptions{ExtraPredicates: map[ast.PredicateSym]ast.Decl{key: decl}}
	result := analysis.AnalyzeStatic([]parse.Document{doc}, options)
	if len(result.Diagnostics) == 0 || result.Diagnostics[0].Code != "analysis.rule" ||
		!strings.Contains(result.Diagnostics[0].Message, "bound variable") {
		t.Fatalf("unexpected host mode result: %+v", result.Diagnostics)
	}
}

func TestStaticPrivateBound(t *testing.T) {
	library := parse.ParseDocument("lib.mg", "Package lib! Decl hidden(X) descr [private()] bound [/number].")
	app := parse.ParseDocument("app.mg", `Use lib! Decl out(X) bound ["lib.hidden"].`)
	result := analysis.AnalyzeStatic([]parse.Document{library, app}, analysis.StaticOptions{})
	if len(result.Diagnostics) == 0 {
		t.Fatal("expected a visibility error")
	}
	d := result.Diagnostics[0]
	if d.Code != "analysis.visibility" || d.Location == nil || d.Location.Source != "app.mg" ||
		app.Text[d.Location.Range.Start:d.Location.Range.End] != "lib.hidden" ||
		len(d.Related) != 1 || d.Related[0].Source != "lib.mg" {
		t.Fatalf("wrong visibility diagnostic: %+v", d)
	}
}
