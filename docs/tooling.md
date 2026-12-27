# Parsing and analysis for tooling

The tooling APIs use the same grammar, AST and Go library as the interpreter.
Use them to inspect source, recover valid constructs from incomplete input and
check assembled programs without evaluating them.

## Parsing a document

```go
doc := parse.ParseDocument("memory:example", "p(\"é\").\nq(X) :- X = fn:")
for _, token := range doc.Tokens {
    if !token.Hidden && !token.EOF {
        fmt.Println(token.Kind, doc.Text[token.Range.Start:token.Range.End])
    }
}
for _, construct := range doc.Constructs {
    if construct.Valid && construct.Clause != nil {
        fmt.Println(construct.Clause.Head.Predicate)
    }
}
```

All ranges are half-open byte offsets into the original UTF-8 string.
`Document.Source` preserves the caller's source identifier. Hidden tokens
include comments and whitespace. The EOF token has a zero-width range at
`len(doc.Text)`. Inserted ANTLR tokens have no source range and are excluded
from the token list.

A top-level `Construct` identifies its AST and an occurrence in the current
document. `Occurrence.ID` starts at one, and `Occurrence.Construct` identifies
the owning top-level occurrence. `Range` describes the construct or term, and
`Name` describes the original identifier when present. For string-valued
predicate bounds, `Name` covers the raw contents inside the quotes. Use the
decoded AST value when resolving the predicate. Structurally equal AST values
at different locations have distinct occurrence IDs. Occurrence IDs are valid
for one parse and may change after edits.

Each valid construct passed ANTLR recognition and AST conversion. After a
lexer or parser error, the parser validates each disjoint candidate captured
by the recovery tree at most once. Incomplete constructs can retain source
occurrences without AST values. Recovery depends on the lexer and grammar.
For example, an unterminated string may consume the following text through
EOF. The API preserves whatever tokens and constructs remain available.
The tooling path limits ANTLR lookahead work across recovery attempts and
stops at excessive delimiter nesting. A `parse.limit` diagnostic identifies
the cutoff. The tokens remain available. Strict parsing keeps its existing
behavior.

`source.Diagnostic` reports a stable category, severity and message, with an
optional location and related locations. Lexer, syntax and AST conversion
errors use `parse.lex`, `parse.syntax` and `parse.ast`. Conversion failures
can point to the beginning of a construct when a narrower range is unavailable.

## Analyzing a program

Pass the exact set of source documents that comprise one program. Package
membership and `Use` declarations inside that program follow Mangle's package
rules. Host applications can pass declarative predicate signatures through
`StaticOptions.ExtraPredicates`.

```go
lib := parse.ParseDocument("lib.mg", "Package lib! value(2).")
app := parse.ParseDocument("app.mg", "Use lib! out(X) :- lib.value(X).")
result := analysis.AnalyzeStatic([]parse.Document{lib, app}, analysis.StaticOptions{})
for _, binding := range result.Bindings {
    if binding.Status == analysis.Resolved && binding.Predicate != nil {
        fmt.Println(binding.Origin.Location.Source, *binding.Predicate)
    }
}
for _, diagnostic := range result.Diagnostics {
    fmt.Println(diagnostic.Code, diagnostic.Message)
}
```

`StaticResult.Predicates` indexes declaration and head locations by qualified
`ast.PredicateSym`, including arity. Heads without a declaration contribute
an implicit declaration. Host metadata can have no declaration location.
`Binding` records the written occurrence's resolution status and symbol
identity. A rewritten `StaticClause` has the originating top-level ID, even
if semantic normalization changed the order of its premises. Named variables
share identities within the same top-level construct. Each wildcard has its
own identity.

Static analysis checks declaration well-formedness, package resolution,
predicate and function arity, variable safety, applicable modes,
stratification and temporal recursion. It checks eligible facts and rules with
the existing bounds inference. Facts retain their raw expressions in the
result, including calls such as `fn:div(1,0)` that would fail at runtime.
Static bounds checking reasons about types. Runtime value constraints,
inclusion constraint satisfaction and external data are outside its scope.
Explicit inclusion atoms retain the identity used by upstream desugaring.

Inspect `StaticResult.Bounds` alongside diagnostics. `complete` means the
bounds pass ran and can include type errors. `skipped` applies when bounds
checking was disabled or earlier errors made the result unreliable.
`indeterminate` indicates that a fact's type could not be established
structurally or the bounds checker could not be initialized. A fact with an
indeterminate type suppresses dependent rule bounds checking for that
program. Bounds and recursion failures without reliable source provenance
have a nil location. Syntax errors can suppress program-wide checks while
leaving bindings for validated constructs available. Declaration setup
stops on the first blocking conflict. Other source declarations and rules
can have independent diagnostics once setup succeeds.

| Diagnostic code | Check |
| --- | --- |
| `analysis.package` | Package and import qualification |
| `analysis.visibility` | Visibility of a declaration-bound reference |
| `analysis.declaration` | Declaration conflicts, shape and modes |
| `analysis.declaration_bounds` | Desugaring predicate bounds |
| `analysis.rule` | Rule and fact well-formedness, safety, and arity |
| `analysis.bounds` | Inferred bounds mismatch |
| `analysis.bounds_indeterminate` | Inference could not finish |
| `analysis.stratification` | Recursion through negation or aggregation |
| `analysis.temporal_recursion` | Temporal recursion warnings and errors |
| `analysis.incomplete` | Program-wide checks skipped after earlier diagnostics |

Treat the documents and AST values returned by the tooling APIs as read-only.
Static analysis owns the maps and slices it rewrites and can share unchanged
AST subtrees. It never mutates the input documents or host map. Existing
`parse.Unit`, `analysis.Analyze` and `Analyzer.Analyze` retain their strict
parsing and execution-oriented behavior, including legacy fact evaluation.

## Built-in metadata

```go
for _, symbol := range builtin.FunctionSymbols() {
    info, _ := builtin.LookupFunction(symbol)
    fmt.Println(info.Symbol.Symbol, info.Symbol.Arity, info.Kind)
}
```

Use `FunctionSymbols` and `PredicateSymbols` for deterministic registry
enumeration. `LookupFunction` returns the canonical identity and scalar,
reducer or grouping category. Arity `-1` denotes a variadic function.
`ParametersKnown` distinguishes a known zero-argument signature from missing
parameter metadata. A nil result type means it is unavailable in the registry.
Reducer metadata may describe the collection being reduced, so callable
parameters are exposed only where the registry supports them. `LookupPredicate`
provides modes and the available relation type. `symbols.FunTypeArgs` and
`FunTypeResult` return errors for non-function metadata such as an empty union.
