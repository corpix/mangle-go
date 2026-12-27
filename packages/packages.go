// Copyright 2022 Google LLC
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

// Package packages provides functionality for creating datalog packages.
package packages

import (
	"fmt"
	"slices"
	"strings"

	"bitbucket.org/creachadair/stringset"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	"codeberg.org/TauCeti/mangle-go/symbols"
)

var (
	nameSym = ast.PredicateSym{"name", 1}
)

// Package represents a Melange package.
type Package struct {
	Name  string
	Atoms []ast.Atom
	units []parse.SourceUnit
}

func (p *Package) declarationMappings() (stringset.Set, map[ast.PredicateSym]bool, error) {
	usedPackages := stringset.New(p.Name)
	definedIdentifier := map[ast.PredicateSym]bool{}
	for _, u := range p.units {
		for _, clause := range u.Clauses {
			oldSym := clause.Head.Predicate
			definedIdentifier[oldSym] = true
		}
		for _, decl := range u.Decls {
			if decl.DeclaredAtom.Predicate == symbols.Package {
				continue
			}
			if decl.DeclaredAtom.Predicate == symbols.Use {
				for _, desc := range decl.Descr {
					if desc.Predicate == nameSym {
						if len(desc.Args) != 1 {
							return nil, nil, fmt.Errorf("unexpected length %v", len(desc.Args))
						}
						n, ok := desc.Args[0].(ast.Constant)
						if !ok {
							return nil, nil, fmt.Errorf("unexpected type for name, expected constant")
						}
						v, err := n.StringValue()
						if err != nil {
							return nil, nil, err
						}
						if v == p.Name {
							return nil, nil, fmt.Errorf("used package %q is same as current package", v)
						}
						usedPackages.Add(v)
						break
					}
				}
			}
			oldSym := decl.DeclaredAtom.Predicate
			definedIdentifier[oldSym] = true
		}
	}
	return usedPackages, definedIdentifier, nil
}

// Resolver qualifies source symbols using the definitions and imports of one
// merged package. Treat it as a snapshot of the package at construction time.
type Resolver struct {
	name    string
	defined map[ast.PredicateSym]bool
	used    stringset.Set
}

// Resolver builds the name context shared by package rewriting and tooling.
func (p *Package) Resolver() (*Resolver, error) {
	used, defined, err := p.declarationMappings()
	if err != nil {
		return nil, err
	}
	return &Resolver{name: p.Name, defined: defined, used: used}, nil
}

// Definition qualifies a declaration or clause head in this package.
func (r *Resolver) Definition(sym ast.PredicateSym) ast.PredicateSym {
	if r.name != "" {
		sym.Symbol = r.name + "." + sym.Symbol
	}
	return sym
}

// Reference qualifies a predicate reference. It checks imports but leaves
// declaration existence and visibility to semantic analysis.
func (r *Resolver) Reference(sym ast.PredicateSym) (ast.PredicateSym, error) {
	if r.defined[sym] {
		return r.Definition(sym), nil
	}
	if !r.imported(sym.Symbol) {
		return sym, fmt.Errorf("in package %q, 'Use' declaration for %v not found", r.name, sym)
	}
	return sym, nil
}

func (r *Resolver) imported(name string) bool {
	i := strings.LastIndex(name, ".")
	return i == -1 || r.used.Contains(name[:i])
}

// BoundReference identifies a declaration bound that names a unary predicate.
func BoundReference(term ast.BaseTerm) (ast.PredicateSym, bool) {
	c, ok := term.(ast.Constant)
	if !ok || c.Type != ast.StringType || symbols.WellformedBound(c) == nil {
		return ast.PredicateSym{}, false
	}
	name, err := c.StringValue()
	return ast.PredicateSym{Symbol: name, Arity: 1}, err == nil
}

// RewriteDecl qualifies a source declaration and its predicate bounds.
// The returned declaration may share unchanged subtrees with the input.
func (r *Resolver) RewriteDecl(decl ast.Decl) (ast.Decl, error) {
	decl.DeclaredAtom.Predicate = r.Definition(decl.DeclaredAtom.Predicate)
	decl.Bounds = slices.Clone(decl.Bounds)
	for i, bd := range decl.Bounds {
		decl.Bounds[i].Bounds = slices.Clone(bd.Bounds)
		for j, b := range bd.Bounds {
			if sym, ok := BoundReference(b); ok {
				if r.defined[sym] {
					if r.name != "" {
						decl.Bounds[i].Bounds[j] = ast.String(r.Definition(sym).Symbol)
					}
				} else if !r.imported(sym.Symbol) {
					return ast.Decl{}, fmt.Errorf("in package %q, 'Use' declaration for %v not found", r.name, sym.Symbol)
				}
			} else if c, ok := b.(ast.Constant); ok && c.Type != ast.StringType && symbols.WellformedBound(c) != nil {
				return ast.Decl{}, fmt.Errorf("cannot handle bound %v part of %v for decl %v", c, bd, decl.DeclaredAtom.Predicate.Symbol)
			}
		}
	}
	return decl, nil
}

// Decls returns declarations with rewritten identifiers.
func (p *Package) Decls() ([]ast.Decl, error) {
	r, err := p.Resolver()
	if err != nil {
		return nil, err
	}
	decls := []ast.Decl{}
	for _, u := range p.units {
		for _, decl := range u.Decls {
			if decl.DeclaredAtom.Predicate == symbols.Package || decl.DeclaredAtom.Predicate == symbols.Use {
				continue
			}
			rewritten, err := r.RewriteDecl(decl)
			if err != nil {
				return nil, err
			}
			decls = append(decls, rewritten)
		}
	}
	return decls, nil
}

// RewriteClause qualifies a clause head and its predicate references, including
// temporal literals. The returned clause may share unchanged subtrees.
func (r *Resolver) RewriteClause(clause ast.Clause) (ast.Clause, error) {
	return r.rewriteClause(clause, true)
}

func (r *Resolver) rewriteClause(clause ast.Clause, temporal bool) (ast.Clause, error) {
	clause.Head.Predicate = r.Definition(clause.Head.Predicate)
	clause.Premises = slices.Clone(clause.Premises)
	for i, term := range clause.Premises {
		rewritten, err := r.rewritePremise(term, temporal)
		if err != nil {
			return ast.Clause{}, err
		}
		clause.Premises[i] = rewritten
	}
	return clause, nil
}

func (r *Resolver) rewritePremise(term ast.Term, temporal bool) (ast.Term, error) {
	switch t := term.(type) {
	case ast.Atom:
		sym, err := r.Reference(t.Predicate)
		t.Predicate = sym
		return t, err
	case ast.NegAtom:
		sym, err := r.Reference(t.Atom.Predicate)
		t.Atom.Predicate = sym
		return t, err
	case ast.TemporalAtom:
		if temporal {
			sym, err := r.Reference(t.Atom.Predicate)
			t.Atom.Predicate = sym
			return t, err
		}
	case ast.TemporalLiteral:
		if temporal {
			literal, err := r.rewritePremise(t.Literal, false)
			t.Literal = literal
			return t, err
		}
	}
	return term, nil
}

// Clauses returns clauses with rewritten identifiers.
func (p *Package) Clauses() ([]ast.Clause, error) {
	r, err := p.Resolver()
	if err != nil {
		return nil, err
	}
	clauses := []ast.Clause{}
	for _, u := range p.units {
		for _, clause := range u.Clauses {
			rewritten, err := r.rewriteClause(clause, false)
			if err != nil {
				return nil, err
			}
			clauses = append(clauses, rewritten)
		}
	}
	return clauses, nil
}

func findPackage(decls []ast.Decl) (Package, error) {
	name := ""
	atoms := []ast.Atom{}
	for _, decl := range decls {
		if decl.DeclaredAtom.Predicate != symbols.Package {
			continue
		}
		for _, desc := range decl.Descr {
			if desc.Predicate == nameSym {
				if len(desc.Args) != 1 {
					return Package{}, fmt.Errorf("unexpected length %v", len(desc.Args))
				}
				n, ok := desc.Args[0].(ast.Constant)
				if !ok {
					return Package{}, fmt.Errorf("invalid description %v for name", desc)
				}

				var err error
				name, err = n.StringValue()
				if err != nil {
					return Package{}, err
				}
			} else {
				atoms = append(atoms, desc)
			}
		}
		break
	}
	return Package{Name: name, Atoms: atoms}, nil
}

// Merge merges two packages.
func (p *Package) Merge(other Package) error {
	if other.Name != p.Name {
		return fmt.Errorf("other package name %q does not match this package name %q", other.Name, p.Name)
	}
	p.Atoms = append(p.Atoms, other.Atoms...)
	p.units = append(p.units, other.units...)
	return nil
}

// Extract components from a parse.SourceUnit type.
func Extract(su parse.SourceUnit) (Package, error) {
	pkg, err := findPackage(su.Decls)
	if err != nil {
		return Package{}, err
	}

	pkg.units = append(pkg.units, su)
	return pkg, nil
}
