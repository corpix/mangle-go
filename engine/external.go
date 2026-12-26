// Copyright 2023 Google LLC
//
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
	"fmt"
	"slices"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/factstore"
)

// ExternalPredicateCallback queries a source that is stable for the duration
// of one evaluation. It receives bound inputs, output filters, and optional
// pushdown subgoals. It may ignore filters and pushdown it does not support.
// ExecuteQuery must emit all tuples covered by the restrictions it applies.
//
// Successful lookups, including empty results, can satisfy later requests
// they cover. ShouldQuery may return false when the source has no additional
// matching tuples for this request. A failed query is never marked complete.
// The fact store must not contain stale tuples from a previous source snapshot.
type ExternalPredicateCallback interface {
	// If true, the engine will pass any subgoals of the clause that mention output variables
	// to ExecuteQuery. Otherwise, the pushdown argument will be empty.
	ShouldPushdown() bool
	ShouldQuery(inputs []ast.Constant, filters []ast.BaseTerm, pushdown []ast.Term) bool
	ExecuteQuery(inputs []ast.Constant, filters []ast.BaseTerm, pushdown []ast.Term,
		cb func([]ast.BaseTerm)) error
}

type externalLookup struct {
	input    ast.Atom
	query    ast.Atom
	pushdown []ast.Term
}

func (l externalLookup) covers(input, query ast.Atom, pushdown []ast.Term) bool {
	if !l.input.Equals(input) {
		return false
	}
	if len(l.pushdown) > 0 {
		return l.query.Equals(query) && slices.EqualFunc(l.pushdown, pushdown, ast.Term.Equals)
	}
	var bindings map[ast.Variable]ast.BaseTerm
	for i, arg := range l.query.Args {
		if v, ok := arg.(ast.Variable); ok {
			if v.Symbol == "_" {
				continue
			}
			value := query.Args[i]
			if previous, bound := bindings[v]; bound {
				if !previous.Equals(value) || value.Equals(ast.Variable{Symbol: "_"}) {
					return false
				}
			} else {
				if bindings == nil {
					bindings = make(map[ast.Variable]ast.BaseTerm)
				}
				bindings[v] = value
			}
		} else if !arg.Equals(query.Args[i]) {
			return false
		}
	}
	return true
}

// EvalExternalQuery fetches and delivers matching facts when the query is not
// already covered by a completed lookup. The callback must add the facts to
// this evaluation's store for later lookup.
func (q QueryContext) EvalExternalQuery(query ast.Atom, mode []ast.ArgMode,
	ext ExternalPredicateCallback, pushdown []ast.Term, cb func(fact ast.Atom) error) error {
	if len(mode) != len(query.Args) {
		return fmt.Errorf("mode arity mismatch for external query %v", query)
	}
	var inputs []ast.Constant
	var filters []ast.BaseTerm
	input := ast.Atom{Predicate: query.Predicate, Args: slices.Clone(query.Args)}
	for i, arg := range query.Args {
		if mode[i] == ast.ArgModeInput {
			constant, ok := arg.(ast.Constant)
			if !ok {
				return fmt.Errorf("unbound input in external query %v", query)
			}
			inputs = append(inputs, constant)
		} else {
			filters = append(filters, arg)
			input.Args[i] = ast.Variable{Symbol: "_"}
		}
	}

	key := input.Hash()
	for _, lookup := range q.externalLookups[key] {
		if lookup.covers(input, query, pushdown) {
			return nil
		}
	}
	if !ext.ShouldQuery(inputs, filters, pushdown) {
		return nil
	}

	var emitErr error
	err := ext.ExecuteQuery(inputs, filters, pushdown, func(output []ast.BaseTerm) {
		if emitErr != nil {
			return
		}
		if len(output) != len(filters) {
			emitErr = fmt.Errorf("wrong output arity for external query %v", query)
			return
		}
		args := slices.Clone(query.Args)
		var j int
		for i, arg := range query.Args {
			if mode[i] == ast.ArgModeInput {
				continue
			}
			value, ok := output[j].(ast.Constant)
			if !ok {
				emitErr = fmt.Errorf("nonconstant output for external query %v", query)
				return
			}
			if filter, ok := arg.(ast.Constant); ok && !filter.Equals(value) {
				return
			}
			args[i] = value
			j++
		}
		emitErr = cb(ast.Atom{Predicate: query.Predicate, Args: args})
	})
	if err != nil {
		return err
	}
	if emitErr != nil {
		return emitErr
	}
	if q.externalLookups != nil {
		q.externalLookups[key] = append(q.externalLookups[key], externalLookup{input, query, pushdown})
	}
	return nil
}

func (q QueryContext) externalMode(predicate ast.PredicateSym) ([]ast.ArgMode, error) {
	if decl := q.PredToDecl[predicate]; decl != nil {
		if modes := decl.Modes(); len(modes) > 0 {
			return modes[0], nil
		}
	}
	return nil, fmt.Errorf("missing mode for external predicate %v", predicate)
}

func (q QueryContext) loadExternal(query ast.Atom, mode []ast.ArgMode,
	ext ExternalPredicateCallback, pushdown []ast.Term) error {
	store, ok := q.Store.(factstore.FactStore)
	if !ok {
		return fmt.Errorf("external query %v requires a writable fact store", query)
	}
	return q.EvalExternalQuery(query, mode, ext, pushdown, func(fact ast.Atom) error {
		store.Add(fact)
		return nil
	})
}
