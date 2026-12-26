// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/factstore"
	"codeberg.org/TauCeti/mangle-go/parse"
)

type externalRows struct {
	rows     [][]ast.BaseTerm
	err      error
	pushdown bool
	calls    int
	pushed   int
}

func (s *externalRows) ShouldPushdown() bool { return s.pushdown }

func (s *externalRows) ShouldQuery([]ast.Constant, []ast.BaseTerm, []ast.Term) bool {
	return true
}

func (s *externalRows) ExecuteQuery(inputs []ast.Constant, filters []ast.BaseTerm, pushdown []ast.Term, emit func([]ast.BaseTerm)) error {
	s.calls++
	if !inputs[0].Equals(ast.Number(42)) {
		return nil
	}
	var onlyA bool
	for _, term := range pushdown {
		if atom, ok := term.(ast.Atom); ok && atom.Predicate.Symbol == ":string:contains" &&
			atom.Args[0].Equals(filters[0]) && atom.Args[1].Equals(ast.String("a")) {
			onlyA = true
			s.pushed++
		}
	}
	for _, row := range s.rows {
		if onlyA && !row[0].Equals(ast.String("a")) {
			continue
		}
		if left, ok := filters[0].(ast.Variable); ok && left.Symbol != "_" &&
			len(filters) == 2 && left.Equals(filters[1]) && !row[0].Equals(row[1]) {
			continue
		}
		emit(row)
	}
	return s.err
}

const row = `
Decl row(Key, Value) descr [external(), mode('+', '-')] bound [/number, /string].
`

const pair = `
Decl row(Key, Left, Right) descr [external(), mode('+', '-', '-')] bound [/number, /string, /string].
`

func TestExternalCompleteness(t *testing.T) {
	binary := [][]ast.BaseTerm{{ast.String("a")}, {ast.String("b")}}
	ternary := [][]ast.BaseTerm{
		{ast.String("a"), ast.String("x")},
		{ast.String("a"), ast.String("y")},
		{ast.String("b"), ast.String("x")},
	}

	tests := []struct {
		name      string
		program   string
		rows      [][]ast.BaseTerm
		want      []string
		pushdown  bool
		wantCalls int
		seed      bool
	}{
		{
			name:    "narrow_to_broad",
			program: row + `answer(V) :- row(42, "a"), row(42, V).`,
			rows:    binary, want: []string{`answer("a")`, `answer("b")`},
		},
		{
			name:    "preexisting_fact_without_completion",
			program: row + `answer(V) :- row(42, V).`,
			rows:    binary, want: []string{`answer("a")`, `answer("b")`}, seed: true,
		},
		{
			name:    "broad_to_narrow",
			program: row + `answer(V) :- row(42, V), row(42, "a").`,
			rows:    binary, want: []string{`answer("a")`, `answer("b")`}, wantCalls: 1,
		},
		{
			name:    "same_positive_query",
			program: row + `answer("yes") :- row(42, "a"), row(42, "a").`,
			rows:    binary, want: []string{`answer("yes")`}, wantCalls: 1,
		},
		{
			name:    "overlap_left_first",
			program: pair + `answer(L) :- row(42, "a", _), row(42, L, "x").`,
			rows:    ternary, want: []string{`answer("a")`, `answer("b")`},
		},
		{
			name:    "overlap_right_first",
			program: pair + `answer(R) :- row(42, _, "x"), row(42, "a", R).`,
			rows:    ternary, want: []string{`answer("x")`, `answer("y")`},
		},
		{
			name:    "repeated_output_then_broad",
			program: pair + `answer(V) :- row(42, Equal, Equal), row(42, _, V).`,
			rows: [][]ast.BaseTerm{
				{ast.String("a"), ast.String("a")},
				{ast.String("b"), ast.String("c")},
			},
			want: []string{`answer("a")`, `answer("c")`},
		},
		{
			name: "external_in_deferred_rule",
			program: row + `
Decl present(Bound) descr [deferred(), mode('+')].
present(Inner) :- row(Inner, "b").
answer("yes") :- present(42).
`,
			rows: binary, want: []string{`answer("yes")`},
		},
		{
			name: "negated_external_in_deferred_rule",
			program: row + `
Decl missing(Bound) descr [deferred(), mode('+')].
missing(Inner) :- !row(Inner, "b").
answer("missing") :- missing(42).
`,
			rows: binary,
		},
		{
			name: "negated_external_cold",
			program: row + `
answer("present") :- !row(42, "b").
answer("absent") :- !row(42, "z").
`,
			rows: binary, want: []string{`answer("absent")`},
		},
		{
			name:    "negated_external_after_narrow",
			program: row + `answer("absent") :- row(42, "a"), !row(42, "b").`,
			rows:    binary,
		},
		{
			name:    "negated_external_after_broad",
			program: row + `answer(V) :- row(42, V), !row(42, "b").`,
			rows:    binary, wantCalls: 1,
		},
		{
			name:    "negated_absent_after_broad",
			program: row + `answer(V) :- row(42, V), !row(42, "z").`,
			rows:    binary, want: []string{`answer("a")`, `answer("b")`}, wantCalls: 1,
		},
		{
			name:    "repeated_empty_lookup",
			program: row + `answer("absent") :- !row(42, "z"), !row(42, "z").`,
			rows:    binary, want: []string{`answer("absent")`}, wantCalls: 1,
		},
		{
			name: "negated_derived_after_narrow",
			program: row + `
seen(V) :- row(42, "a"), row(42, V).
answer("missing") :- !seen("b").
`,
			rows: binary,
		},
		{
			name: "negated_derived_after_broad",
			program: row + `
seen(V) :- row(42, V), row(42, "a").
answer("missing") :- !seen("b").
`,
			rows: binary, wantCalls: 1,
		},
		{
			name: "pushed_guard_then_broad",
			program: row + `
answer(V) :- row(42, Limited), :string:contains(Limited, "a"), row(42, V).
`,
			rows: binary, want: []string{`answer("a")`, `answer("b")`}, pushdown: true,
		},
	}

	for _, test := range tests {
		for _, order := range []string{"written", "reordered"} {
			t.Run(test.name+"/"+order, func(t *testing.T) {
				unit, err := parse.Unit(strings.NewReader(test.program))
				if err != nil {
					t.Fatal(err)
				}
				program, err := analysis.AnalyzeOneUnit(unit, nil)
				if err != nil {
					t.Fatal(err)
				}
				store := factstore.NewSimpleInMemoryStore()
				if test.seed {
					store.Add(ast.NewAtom("row", ast.Number(42), ast.String("a")))
				}
				callback := &externalRows{rows: test.rows, pushdown: test.pushdown}
				predicate := ast.PredicateSym{Symbol: "row", Arity: len(test.rows[0]) + 1}
				opts := []EvalOption{
					WithDeterministicOrder(),
					WithExternalPredicates(map[ast.PredicateSym]ExternalPredicateCallback{predicate: callback}),
				}
				if order == "reordered" {
					opts = append(opts, WithPremiseReordering())
				}
				err = EvalProgram(program, store, opts...)
				if err != nil {
					t.Fatal(err)
				}

				var got []string
				query := ast.NewQuery(ast.PredicateSym{Symbol: "answer", Arity: 1})
				err = store.GetFacts(query, func(fact ast.Atom) error {
					got = append(got, fact.String())
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				slices.Sort(got)
				if !slices.Equal(got, test.want) {
					t.Errorf("answers = %v, want %v (callback calls=%d, pushed=%d)",
						got, test.want, callback.calls, callback.pushed)
				}
				if test.wantCalls > 0 && callback.calls != test.wantCalls {
					t.Errorf("callback calls = %d, want %d", callback.calls, test.wantCalls)
				}
				if test.pushdown && callback.pushed == 0 {
					t.Error("the guard was never pushed to the callback")
				}
			})
		}
	}
}

func TestExternalLookupRetriesAfterError(t *testing.T) {
	failure := errors.New("incomplete external result")
	query := ast.NewAtom("row", ast.Number(42), ast.Variable{Symbol: "Output"})
	mode := []ast.ArgMode{ast.ArgModeInput, ast.ArgModeOutput}
	for _, failSource := range []bool{false, true} {
		store := factstore.NewSimpleInMemoryStore()
		q := QueryContext{Store: store, externalLookups: make(map[uint64][]externalLookup)}
		source := &externalRows{rows: [][]ast.BaseTerm{{ast.String("a")}}}
		if failSource {
			source.err = failure
		}
		err := q.EvalExternalQuery(query, mode, source, nil, func(fact ast.Atom) error {
			if !failSource {
				return failure
			}
			store.Add(fact)
			return nil
		})
		if !errors.Is(err, failure) {
			t.Fatalf("source failure %v: got %v, want %v", failSource, err, failure)
		}

		source.err = nil
		source.rows = append(source.rows, []ast.BaseTerm{ast.String("b")})
		for range 2 {
			err = q.EvalExternalQuery(query, mode, source, nil, func(fact ast.Atom) error {
				store.Add(fact)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if source.calls != 2 || !store.Contains(ast.NewAtom("row", ast.Number(42), ast.String("b"))) {
			t.Fatalf("source failure %v: got %d calls and %v, want 2 calls and both rows", failSource, source.calls, store)
		}
	}
}
