package parse

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse/gen"
	"codeberg.org/TauCeti/mangle-go/source"
)

// Token is a real lexer token. Hidden tokens include comments and whitespace.
// EOF is represented by a zero-width token at the end of the document.
type Token struct {
	Range  source.Range
	Kind   string
	Hidden bool
	EOF    bool
}

// OccurrenceKind describes the source role of an occurrence.
type OccurrenceKind string

const (
	PackageName       OccurrenceKind = "package"
	ImportName        OccurrenceKind = "import"
	Declaration       OccurrenceKind = "declaration"
	DeclaredPredicate OccurrenceKind = "declared_predicate"
	Rule              OccurrenceKind = "rule"
	Fact              OccurrenceKind = "fact"
	HeadPredicate     OccurrenceKind = "head_predicate"
	Predicate         OccurrenceKind = "predicate"
	Inclusion         OccurrenceKind = "inclusion"
	Descriptor        OccurrenceKind = "descriptor"
	Bound             OccurrenceKind = "bound"
	Function          OccurrenceKind = "function"
	Variable          OccurrenceKind = "variable"
	TermOccurrence    OccurrenceKind = "term"
	Transform         OccurrenceKind = "transform"
	Temporal          OccurrenceKind = "temporal"
)

// Occurrence represents a syntax occurrence, even when its AST value equals
// another occurrence's value. IDs start at one and are local to the Document.
// Construct is the ID of the containing top-level occurrence, including itself.
// Value contains the original AST visitor result where available. Treat it and
// the AST in Construct as read-only. Recovered occurrences have nil Value.
type Occurrence struct {
	ID        int
	Construct int
	Kind      OccurrenceKind
	Range     source.Range
	Name      *source.Range
	Value     any
}

// Construct is a top-level declaration, directive, fact, or rule.
// Exactly one AST pointer is set when Valid is true.
type Construct struct {
	Occurrence int
	Valid      bool
	Decl       *ast.Decl
	Clause     *ast.Clause
}

// Document contains the original source and the available results of parsing it.
// Source may be a path, URI, or any identifier supplied by the caller.
type Document struct {
	Source      string
	Text        string
	Tokens      []Token
	Constructs  []Construct
	Occurrences []Occurrence
	Diagnostics []source.Diagnostic
}

// ParseDocument parses source for tooling. It preserves current tokens and
// recovered syntax on errors. Only independently validated constructs contain
// AST values. Recovery is limited to disjoint top-level spans recognized by
// ANTLR, with at most one validation pass over each. Lexer errors can consume
// subsequent text, and a construct may be absent from the recovered tree.
func ParseDocument(id, text string) Document {
	doc := Document{Source: id, Text: text}
	offsets := newByteOffsets(text, 0)
	p, _ := newParser(text)
	defer p.reset()
	p.onSyntax = func(recognizer antlr.Recognizer, offending any, line, column int, message string) {
		code := "parse.syntax"
		if _, ok := recognizer.(antlr.Lexer); ok {
			code = "parse.lex"
		}
		token, _ := offending.(antlr.Token)
		span, ok := offsets.token(token)
		if !ok {
			span = offsets.point(line, column)
		}
		doc.diagnose(code, message, span)
	}
	stream := p.parser.GetTokenStream().(*antlr.CommonTokenStream)
	stream.Fill()
	budget := documentBudget{remaining: 8192 + 128*len(stream.GetAllTokens())}
	program, at := documentProgram(p, stream, &budget)
	hadSyntaxErrors := len(doc.Diagnostics) > 0
	if budget.limited {
		doc.limit(at, offsets)
	}
	for _, tok := range stream.GetAllTokens() {
		span, ok := offsets.token(tok)
		if !ok {
			continue
		}
		kind := "EOF"
		if tok.GetTokenType() != antlr.TokenEOF {
			kind = p.lexer.SymbolicNames[tok.GetTokenType()]
			if kind == "" {
				kind = p.lexer.LiteralNames[tok.GetTokenType()]
			}
		}
		doc.Tokens = append(doc.Tokens, Token{
			Range: span, Kind: kind, Hidden: tok.GetChannel() != antlr.TokenDefaultChannel, EOF: tok.GetTokenType() == antlr.TokenEOF,
		})
	}
	if program == nil {
		return doc
	}
	var lastEnd int
	for _, child := range program.GetChildren() {
		ctx, ok := child.(antlr.ParserRuleContext)
		if !ok {
			continue
		}
		span, ok := offsets.context(ctx)
		if !ok {
			continue
		}
		switch {
		case !hadSyntaxErrors && (!budget.limited || completeBeforeLimit(ctx)):
			doc.convertConstruct(p, ctx, offsets)
		case !budget.limited && span.Start >= lastEnd:
			doc.recoverConstruct(ctx, span, offsets, &budget)
		default:
			doc.addConstruct(ctx, offsets, nil)
		}
		lastEnd = max(lastEnd, span.End)
	}
	return doc
}

func (d *Document) diagnose(code, message string, span source.Range) {
	d.Diagnostics = append(d.Diagnostics, source.Diagnostic{
		Code: code, Severity: source.Error, Message: message,
		Location: &source.Location{Source: d.Source, Range: span},
	})
}

func (d *Document) limit(token antlr.Token, offsets byteOffsets) {
	span, ok := offsets.token(token)
	if !ok {
		span = offsets.point(0, 0)
	}
	d.diagnose("parse.limit", "source exceeds the tooling parser's work or nesting limit", span)
}

func completeBeforeLimit(ctx antlr.ParserRuleContext) bool {
	stop := ctx.GetStop()
	return stop != nil && (stop.GetText() == "." || stop.GetText() == "!")
}

func (d *Document) recoverConstruct(ctx antlr.ParserRuleContext, span source.Range, offsets byteOffsets, budget *documentBudget) {
	text := d.Text[span.Start:span.End]
	p, _ := newParser(text)
	defer p.reset()
	stream := p.parser.GetTokenStream().(*antlr.CommonTokenStream)
	stream.Fill()
	program, at := documentProgram(p, stream, budget)
	if budget.limited {
		d.limit(at, newByteOffsets(text, span.Start))
	} else if program != nil && len(p.errors.errors) == 0 && len(program.GetChildren()) == 1 {
		children := program.GetChildren()
		local := children[0].(antlr.ParserRuleContext)
		if local.GetRuleIndex() == ctx.GetRuleIndex() {
			d.convertConstruct(p, local, newByteOffsets(text, span.Start))
			return
		}
	}
	d.addConstruct(ctx, offsets, nil)
}

func (d *Document) convertConstruct(p *Parser, ctx antlr.ParserRuleContext, offsets byteOffsets) {
	p.errors.onAdd = func(message string, line, column int) {
		span := offsets.point(line, column)
		if line <= 0 {
			span, _ = offsets.context(ctx)
		}
		d.diagnose("parse.ast", message, span)
	}
	before := len(d.Diagnostics)
	p.values = make(map[antlr.ParseTree]any)
	p.Visit(ctx)
	if len(d.Diagnostics) != before {
		p.values = nil
	}
	d.addConstruct(ctx, offsets, p.values)
}

func (d *Document) addConstruct(ctx antlr.ParserRuleContext, offsets byteOffsets, values map[antlr.ParseTree]any) {
	id := len(d.Occurrences) + 1
	kind := Declaration
	span, _ := offsets.context(ctx)
	var name *source.Range
	switch node := ctx.(type) {
	case *gen.PackageDeclContext:
		kind, name = PackageName, offsets.name(node.NAME())
	case *gen.UseDeclContext:
		kind, name = ImportName, offsets.name(node.NAME())
	case *gen.DeclContext:
		name = offsets.atomName(node.Atom())
	case *gen.ClauseContext:
		kind, name = Fact, offsets.atomName(node.Atom())
		if node.ClauseBody() != nil {
			kind = Rule
		}
	}
	construct := Construct{Occurrence: id}
	switch value := values[ctx].(type) {
	case ast.Decl:
		construct.Valid, construct.Decl = true, &value
	case ast.Clause:
		construct.Valid, construct.Clause = true, &value
	}
	d.Constructs = append(d.Constructs, construct)
	d.Occurrences = append(d.Occurrences, Occurrence{
		ID: id, Construct: id, Kind: kind, Range: span, Name: name, Value: values[ctx],
	})
	for _, child := range ctx.GetChildren() {
		d.addOccurrences(child, id, kind, offsets, values)
	}
}

func (d *Document) addOccurrences(tree antlr.Tree, top int, region OccurrenceKind, offsets byteOffsets, values map[antlr.ParseTree]any) {
	ctx, ok := tree.(antlr.ParserRuleContext)
	if !ok {
		return
	}
	var kind OccurrenceKind
	var name *source.Range
	value := values[ctx]
	switch node := ctx.(type) {
	case *gen.AtomContext:
		switch region {
		case Declaration:
			region = DeclaredPredicate
		case Rule, Fact:
			region = HeadPredicate
		}
	case *gen.ClauseBodyContext:
		region = Predicate
	case *gen.LiteralOrFmlContext:
		kind = TermOccurrence
		for _, operator := range []antlr.TerminalNode{node.LESS(), node.LESSEQ(), node.GREATER(), node.GREATEREQ()} {
			if name := offsets.name(operator); name != nil {
				span, ok := offsets.context(ctx)
				if ok {
					d.addOccurrence(top, Predicate, span, name, value)
				}
			}
		}
	case *gen.ConstraintsBlockContext:
		region = Inclusion
	case *gen.DescrBlockContext:
		region = Descriptor
	case *gen.BoundsBlockContext:
		region = Bound
	case *gen.TransformContext:
		kind = Transform
	case *gen.LetStmtContext:
		kind = Transform
		if lhs := offsets.name(node.VARIABLE()); lhs != nil {
			var variable any
			if stmt, ok := value.(ast.TransformStmt); ok && stmt.Var != nil {
				variable = *stmt.Var
			}
			d.addOccurrence(top, Variable, *lhs, lhs, variable)
		}
	case *gen.TemporalAnnotationContext, *gen.TemporalOperatorContext:
		kind = Temporal
	case *gen.TemporalBoundContext:
		kind, name = Temporal, offsets.name(node.VARIABLE())
		if name != nil {
			var variable any
			if bound, ok := value.(ast.TemporalBound); ok {
				variable = bound.Variable
			}
			d.addOccurrence(top, Variable, *name, name, variable)
		}
	case *gen.ApplContext:
		kind, name = region, offsets.name(node.NAME())
		if name != nil && strings.HasPrefix(d.Text[name.Start:name.End], "fn:") {
			kind = Function
		}
		if kind == PackageName || kind == ImportName {
			kind = Descriptor
		}
	case *gen.VarContext:
		kind, name = Variable, offsets.name(node.VARIABLE())
	case *gen.DotTypeContext:
		kind, name = TermOccurrence, offsets.name(node.DOT_TYPE())
	case *gen.StrContext:
		kind = TermOccurrence
		if _, ok := node.GetParent().(*gen.BoundsBlockContext); ok {
			kind, name = Bound, offsets.name(node.STRING())
			if name != nil && name.End-name.Start >= 2 {
				name.Start++
				name.End--
			}
		}
	case gen.ITermContext:
		kind = TermOccurrence
	}
	if span, ok := offsets.context(ctx); kind != "" && ok {
		d.addOccurrence(top, kind, span, name, value)
	}
	for _, child := range ctx.GetChildren() {
		d.addOccurrences(child, top, region, offsets, values)
	}
}

func (d *Document) addOccurrence(top int, kind OccurrenceKind, span source.Range, name *source.Range, value any) {
	d.Occurrences = append(d.Occurrences, Occurrence{
		ID: len(d.Occurrences) + 1, Construct: top, Kind: kind, Range: span, Name: name, Value: value,
	})
}

type byteOffsets struct {
	bytes []int
	lines []int
}

func newByteOffsets(text string, base int) byteOffsets {
	offsets := byteOffsets{lines: []int{0}}
	for i, r := range text {
		offsets.bytes = append(offsets.bytes, base+i)
		if r == '\n' {
			offsets.lines = append(offsets.lines, len(offsets.bytes))
		}
	}
	offsets.bytes = append(offsets.bytes, base+len(text))
	return offsets
}

func (o byteOffsets) point(line, column int) source.Range {
	index := len(o.bytes) - 1
	if line > 0 && line <= len(o.lines) {
		index = min(index, o.lines[line-1]+max(0, column))
	}
	return source.Range{Start: o.bytes[index], End: o.bytes[index]}
}

func (o byteOffsets) token(t antlr.Token) (source.Range, bool) {
	if t == nil || t.GetTokenIndex() < 0 {
		return source.Range{}, false
	}
	if t.GetTokenType() == antlr.TokenEOF {
		return o.point(0, 0), true
	}
	start, end := t.GetStart(), t.GetStop()+1
	if start < 0 || start >= end || end >= len(o.bytes) {
		return source.Range{}, false
	}
	return source.Range{Start: o.bytes[start], End: o.bytes[end]}, true
}

func (o byteOffsets) context(ctx antlr.ParserRuleContext) (source.Range, bool) {
	start, ok := o.token(ctx.GetStart())
	end, endOK := o.token(ctx.GetStop())
	return source.Range{Start: start.Start, End: end.End}, ok && endOK && start.Start <= end.End
}

func (o byteOffsets) name(t antlr.TerminalNode) *source.Range {
	if t != nil {
		if span, ok := o.token(t.GetSymbol()); ok {
			return &span
		}
	}
	return nil
}

func (o byteOffsets) atomName(atom gen.IAtomContext) *source.Range {
	if atom != nil {
		if app, ok := atom.Term().(*gen.ApplContext); ok {
			return o.name(app.NAME())
		}
	}
	return nil
}
