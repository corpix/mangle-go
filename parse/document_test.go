package parse_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	"codeberg.org/TauCeti/mangle-go/source"
)

func TestDocumentSourceRanges(t *testing.T) {
	text := "Package lib!\r\n" +
		"Use store! # γ😀\r\n" +
		"Decl p(A, B) temporal.\r\n" +
		"p(\"é😀\", `α\r\nβ`) @[2024-01-01].\r\n" +
		"p(X, X) @[T] :- store.get(X) @[T] |> let X = fn:plus(X, 1)."
	doc := parse.ParseDocument("mem://document", text)
	if doc.Text != text || doc.Source != "mem://document" || len(doc.Diagnostics) != 0 || len(doc.Constructs) != 5 {
		t.Fatalf("unexpected document: %+v", doc)
	}
	for i, c := range doc.Constructs {
		if !c.Valid || doc.Occurrences[c.Occurrence-1].Construct != c.Occurrence {
			t.Fatalf("construct %d has no AST or origin: %+v", i, c)
		}
	}
	eof := doc.Tokens[len(doc.Tokens)-1]
	if !eof.EOF || eof.Range != (source.Range{Start: len(text), End: len(text)}) {
		t.Fatalf("unexpected EOF: %+v", eof)
	}
	var comment, multiline bool
	for _, token := range doc.Tokens {
		switch text[token.Range.Start:token.Range.End] {
		case "# γ😀\r":
			comment = token.Hidden
		case "`α\r\nβ`":
			multiline = !token.Hidden
		}
	}
	if !comment || !multiline {
		t.Fatalf("missing hidden comment or multiline literal")
	}
	want := map[parse.OccurrenceKind]string{
		parse.PackageName: "lib", parse.ImportName: "store",
		parse.DeclaredPredicate: "p", parse.Predicate: "store.get",
		parse.Function: "fn:plus", parse.Variable: "T",
	}
	var equalVariables []parse.Occurrence
	for _, occ := range doc.Occurrences {
		if occ.Name == nil {
			continue
		}
		got := text[occ.Name.Start:occ.Name.End]
		if got == want[occ.Kind] {
			delete(want, occ.Kind)
		}
		if occ.Kind == parse.Variable && got == "X" {
			equalVariables = append(equalVariables, occ)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing occurrence kinds: %v", want)
	}
	if len(equalVariables) != 5 {
		t.Fatalf("unexpected variable occurrences: %v", equalVariables)
	}
	first, second := equalVariables[0], equalVariables[1]
	if first.ID == second.ID || first.Range == second.Range || first.Value != (ast.Variable{Symbol: "X"}) || first.Value != second.Value {
		t.Fatalf("same-name variables lost occurrence identity: %+v, %+v", first, second)
	}
}

func TestDocumentRecovery(t *testing.T) {
	cases := []struct {
		name, text, firstCode string
		wantValid             int
		wantLast              string
	}{
		{"missing parenthesis", "one().\nbroken(1.\nlater().", "parse.syntax", 2, "later"},
		{"missing period", "broken(1)\nlater().", "parse.syntax", 1, "later"},
		{"unfinished application", "broken(X) :- input(X,\nlater().", "parse.syntax", 1, "later"},
		{"malformed aggregation", "broken(X) :- p(X) |> do fn:group_by(X), let .\nlater().", "parse.syntax", 1, "later"},
		{"unfinished rule", "broken(X) :-", "parse.syntax", 0, ""},
		{"unfinished declaration", "Decl edge(X,", "parse.syntax", 0, ""},
		{"function prefix", "p(X) :- X = fn:", "parse.syntax", 0, ""},
		{"bad visitor term", "broken(1) :- 3.\nlater().", "parse.ast", 1, "later"},
		{"lexer error", "p(\"é😀\", §).\nlater().", "parse.lex", 1, "later"},
		{"unterminated string", "p(\"broken\nlater().", "parse.lex", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := parse.ParseDocument("test", tc.text)
			if len(doc.Diagnostics) == 0 || doc.Diagnostics[0].Code != tc.firstCode {
				t.Fatalf("unexpected diagnostics: %+v", doc.Diagnostics)
			}
			for _, diagnostic := range doc.Diagnostics {
				if diagnostic.Location == nil || diagnostic.Location.Source != "test" ||
					diagnostic.Severity != source.Error {
					t.Fatalf("missing attribution: %+v", diagnostic)
				}
			}
			var valid int
			var last string
			for _, construct := range doc.Constructs {
				if construct.Valid {
					valid++
					last = construct.Clause.Head.Predicate.Symbol
				} else if construct.Clause != nil || construct.Decl != nil {
					t.Fatalf("recovered construct has AST: %+v", construct)
				}
			}
			if valid != tc.wantValid || last != tc.wantLast {
				t.Fatalf("validated %d constructs, last %q: %+v", valid, last, doc.Constructs)
			}
			if _, err := parse.Unit(strings.NewReader(tc.text)); err == nil {
				t.Fatal("strict parser accepted invalid input")
			}
			if tc.name == "function prefix" {
				var found bool
				for _, token := range doc.Tokens {
					if tc.text[token.Range.Start:token.Range.End] == "fn:" {
						found = token.Kind == "NAME"
					}
				}
				if !found {
					t.Fatal("lexer did not preserve fn:")
				}
			}
			if tc.name == "lexer error" {
				want := strings.Index(tc.text, "§")
				if got := doc.Diagnostics[0].Location.Range.Start; got != want {
					t.Fatalf("lexer error at byte %d, want %d", got, want)
				}
			}
			checkDocumentRanges(t, doc)
		})
	}
}

func checkDocumentRanges(t *testing.T, doc parse.Document) {
	t.Helper()
	check := func(span source.Range) {
		t.Helper()
		if span.Start < 0 || span.End < span.Start || span.End > len(doc.Text) {
			t.Fatalf("invalid byte range: %v", span)
		}
		if utf8.ValidString(doc.Text) && !utf8.ValidString(doc.Text[span.Start:span.End]) {
			t.Fatalf("range splits a rune: %v", span)
		}
	}
	for _, tok := range doc.Tokens {
		check(tok.Range)
		if !tok.EOF && tok.Range.Start == tok.Range.End {
			t.Fatal("synthetic token exposed as source")
		}
	}
	for _, occ := range doc.Occurrences {
		check(occ.Range)
		if occ.Name != nil {
			check(*occ.Name)
		}
	}
	for _, diagnostic := range doc.Diagnostics {
		check(diagnostic.Location.Range)
	}
}

func FuzzParseDocument(f *testing.F) {
	for _, input := range []string{
		"Package lib! Decl p(X). p(2).", "p(\"é😀\", §).\r\nlater().",
		"p(X) :- foo(X) |> do fn:group_by(X), let . later().", "p(X) :- X = fn:",
		"p(1) :- 3.", "p(\"foo\n",
	} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 2048 {
			t.Skip()
		}
		doc := parse.ParseDocument("fuzz", input)
		checkDocumentRanges(t, doc)
	})
}

func TestDocumentReportsNestingLimit(t *testing.T) {
	text := "ok().\np(" + strings.Repeat("fn:list(", 80) + "0" + strings.Repeat(")", 80) + ")."
	doc := parse.ParseDocument("deep", text)
	if len(doc.Diagnostics) != 1 || doc.Diagnostics[0].Code != "parse.limit" {
		t.Fatalf("unexpected diagnostics: %+v", doc.Diagnostics)
	}
	if len(doc.Constructs) == 0 || !doc.Constructs[0].Valid || doc.Constructs[0].Clause.Head.Predicate.Symbol != "ok" {
		t.Fatalf("work limit lost an already parsed construct: %+v", doc.Constructs)
	}
	if !doc.Tokens[len(doc.Tokens)-1].EOF {
		t.Fatal("work limit lost the token stream")
	}
	if _, err := parse.Unit(strings.NewReader(text)); err != nil {
		t.Fatalf("strict parser unexpectedly uses tooling limits: %v", err)
	}
}
