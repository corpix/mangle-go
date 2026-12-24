package interpreter

import (
	"testing"

	"codeberg.org/TauCeti/mangle-go/ast"
)

func testCompleter(t *testing.T) *completer {
	i := &Interpreter{
		knownPredicates: map[ast.PredicateSym]ast.Decl{
			ast.PredicateSym{"teacher", 2}: {},
			ast.PredicateSym{"volunteer", 3}: {},
			ast.PredicateSym{"path", 2}: {},
		},
	}
	return &completer{i: i}
}

func TestCompleterMetaCommands(t *testing.T) {
	c := testCompleter(t)
	// At start of line, typing "::l" should complete ::load.
	result, length := c.Do([]rune("::l"), 3)
	if length != 3 {
		t.Errorf("expected length 3 (cursor pos), got %d", length)
	}
	found := false
	for _, r := range result {
		if string(r) == "oad " {
			found = true
		}
	}
	if !found {
		t.Errorf("expected 'oad ' in completions for '::l', got %v", result)
	}
}

func TestCompleterMetaCommandColon(t *testing.T) {
	c := testCompleter(t)
	result, _ := c.Do([]rune(":"), 1)
	found := false
	for _, r := range result {
		s := string(r)
		if s == ":load " || s == ":show " || s == ":pop" || s == ":help" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected meta-command completions for ':', got %v", result)
	}
}

func TestCompleterPredicateAfterQuestionMark(t *testing.T) {
	c := testCompleter(t)
	// ?te -> ?teacher: offset is cursor pos (3), suffix is "acher"
	result, length := c.Do([]rune("?te"), 3)
	if length != 3 {
		t.Errorf("expected length 3 (cursor pos), got %d", length)
	}
	got := string(result[0])
	if got != "acher" {
		t.Errorf("expected 'acher' suffix after '?te', got %q", got)
	}
}

func TestCompleterPredicateInBody(t *testing.T) {
	c := testCompleter(t)
	// "  volu" -> "  volunteer": offset is cursor pos (6), suffix is "nteer"
	result, length := c.Do([]rune("  volu"), 6)
	if length != 6 {
		t.Errorf("expected length 6 (cursor pos), got %d", length)
	}
	got := string(result[0])
	if got != "nteer" {
		t.Errorf("expected 'nteer' suffix, got %q", got)
	}
}

func TestCompleterFnFunction(t *testing.T) {
	c := testCompleter(t)
	// "fn:su" -> "fn:sum"
	result, _ := c.Do([]rune("fn:su"), 5)
	var found bool
	for _, r := range result {
		if string(r) == "m" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected fn:sum completion, got %v", result)
	}
}

func TestCompleterDotType(t *testing.T) {
	c := testCompleter(t)
	// ".Pa" -> ".Pair"
	result, length := c.Do([]rune(".Pa"), 3)
	if length != 3 {
		t.Errorf("expected length 3 (cursor pos), got %d", length)
	}
	found := false
	for _, r := range result {
		if string(r) == "ir" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected '.Pair' completion for '.Pa', got %v", result)
	}
}

func TestCompleterDotTypeList(t *testing.T) {
	c := testCompleter(t)
	// ".L" -> ".List" (and maybe other .L* names)
	result, _ := c.Do([]rune(".L"), 2)
	found := false
	for _, r := range result {
		if string(r) == "ist" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected '.List' completion for '.L', got %v", result)
	}
}

func TestCompleterDotTypeAfterBracket(t *testing.T) {
	c := testCompleter(t)
	// "bound [.Pa" -> ".Pair"
	result, _ := c.Do([]rune("bound [.Pa"), 10)
	found := false
	for _, r := range result {
		if string(r) == "ir" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected '.Pair' completion after '[.', got %v", result)
	}
}
