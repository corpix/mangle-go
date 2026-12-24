package interpreter

import (
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/symbols"
)

// commandNames are the interpreter meta-commands available at the start of a line.
var commandNames = []string{
	"::load ",
	"::show ",
	"::pop",
	"::help",
}

// dotTypeNames are the dot-prefixed type expressions usable in Decl bounds.
// Each `.X` is parsed as `fn:X` internally (see parse.VisitDotType).
// Inferred from symbols package rather than hardcoded strings.
var dotTypeNames []string

func init() {
	syms := []ast.FunctionSym{
		symbols.PairType, symbols.TupleType, symbols.OptionType,
		symbols.ListType, symbols.MapType, symbols.StructType,
		symbols.UnionType, symbols.SingletonType, symbols.TaggedUnionType,
		symbols.FunType, symbols.RelType,
		symbols.Optional, // fn:opt -> .opt
	}
	dotTypeNames = make([]string, 0, len(syms))
	for _, s := range syms {
		name := strings.TrimPrefix(s.Symbol, "fn:")
		dotTypeNames = append(dotTypeNames, "."+name)
	}
	sort.Strings(dotTypeNames)
}

// completer implements readline.AutoCompleter for the Mangle interpreter.
// It completes:
//   - meta-commands (::load, ::show, ::pop, ::help) at the start of a line
//   - predicate names after a leading "?" (e.g. ?te -> ?teacher)
//   - dot-prefixed type expressions (e.g. .Pa -> .Pair)
//   - predicate names and fn:* built-in functions elsewhere (rule bodies/heads)
type completer struct {
	i *Interpreter
}

// Do implements readline.AutoCompleter.
// length is the position where completion text is inserted (cursor position).
// newLine contains the suffixes to insert at that position.
func (c *completer) Do(line []rune, pos int) (newLine [][]rune, length int) {
	input := string(line[:pos])

	// Find the start of the current word.
	wordStart := pos
	for wordStart > 0 {
		ch := input[wordStart-1]
		if ch == ' ' || ch == '\t' || ch == ',' || ch == '.' || ch == '(' || ch == ')' || ch == '?' {
			break
		}
		wordStart--
	}

	prefix := strings.TrimLeft(input[wordStart:], " \t")

	switch {
	case wordStart == 0 && strings.HasPrefix(input, ":"):
		// Meta-command at start of line: complete ::load, ::show, ::pop, ::help.
		return completeCandidates(prefix, commandNames), pos

	case strings.HasPrefix(prefix, "?"):
		// Predicate after "?". Match predicate names against text after "?".
		predPrefix := prefix
		var result [][]rune
		seen := make(map[string]bool)
		for p := range c.i.knownPredicates {
			name := p.Symbol
			if strings.HasPrefix(name, predPrefix) && !seen[name] {
				seen[name] = true
				result = append(result, []rune(name[len(predPrefix):]))
			}
		}
		sort.Slice(result, func(i, j int) bool {
			return string(result[i]) < string(result[j])
		})
		return result, pos

	case wordStart > 0 && input[wordStart-1] == '.':
		// Dot-prefixed type expression: complete .Pair, .List, .Struct, etc.
		// The current word is the text after the dot (e.g. "Pa" in ".Pa").
		dotPrefix := "." + prefix
		return completeCandidates(dotPrefix, dotTypeNames), pos

	default:
		// Predicate names and fn:* built-in functions.
		candidates := make([]string, 0, len(c.i.knownPredicates)+len(fnFunctionNames()))
		for p := range c.i.knownPredicates {
			candidates = append(candidates, p.Symbol)
		}
		candidates = append(candidates, fnFunctionNames()...)
		return completeCandidates(prefix, candidates), pos
	}
}

func completeCandidates(prefix string, candidates []string) [][]rune {
	var result [][]rune
	seen := make(map[string]bool)
	for _, cand := range candidates {
		if strings.HasPrefix(cand, prefix) && !seen[cand] {
			seen[cand] = true
			result = append(result, []rune(cand[len(prefix):]))
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return string(result[i]) < string(result[j])
	})
	return result
}

// fnFunctionNames returns all fn:* built-in function names for completion.
func fnFunctionNames() []string {
	fns := []ast.FunctionSym{
		symbols.Plus, symbols.Minus, symbols.Mult, symbols.Div, symbols.Mod,
		symbols.FloatPlus, symbols.FloatMult, symbols.FloatDiv,
		symbols.Sqrt,
		symbols.Collect, symbols.CollectDistinct, symbols.CollectToMap,
		symbols.PickAny,
		symbols.Max, symbols.FloatMax, symbols.DurationMax, symbols.TimeMax,
		symbols.Min, symbols.FloatMin, symbols.DurationMin, symbols.TimeMin,
		symbols.Sum, symbols.FloatSum, symbols.DurationSum,
		symbols.Count, symbols.CountDistinct, symbols.Avg,
		symbols.GroupBy,
		symbols.Append, symbols.ListGet, symbols.ListContains, symbols.Len, symbols.Cons,
		symbols.Pair, symbols.MapGet, symbols.StructGet, symbols.Tuple,
		symbols.Some, symbols.List, symbols.Map, symbols.Struct,
		symbols.FunType,
		symbols.IntervalStart, symbols.IntervalEnd, symbols.IntervalDuration,
	}
	names := make([]string, 0, len(fns))
	for _, sym := range fns {
		names = append(names, sym.Symbol)
	}
	sort.Strings(names)
	return names
}
