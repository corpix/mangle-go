package parse

import (
	"github.com/antlr4-go/antlr/v4"

	"codeberg.org/TauCeti/mangle-go/parse/gen"
)

const maxDocumentNesting = 64

type documentBudget struct {
	remaining int
	limited   bool
}

type documentLimit struct {
	token antlr.Token
}

type documentTokenStream struct {
	*antlr.CommonTokenStream
	budget   *documentBudget
	maxIndex int
}

func (s *documentTokenStream) LT(k int) antlr.Token {
	tok := s.CommonTokenStream.LT(k)
	if s.budget.remaining <= 0 || (tok != nil && s.maxIndex >= 0 && tok.GetTokenIndex() >= s.maxIndex) {
		// Abort inside ANTLR lookahead, which has no cancellation hook.
		panic(documentLimit{token: tok})
	}
	s.budget.remaining--
	return tok
}

func (s *documentTokenStream) LA(k int) int {
	return s.LT(k).GetTokenType()
}

func (s *documentTokenStream) Consume() {
	s.LT(1)
	s.CommonTokenStream.Consume()
}

func documentProgram(p *Parser, tokens *antlr.CommonTokenStream, budget *documentBudget) (program gen.IProgramContext, at antlr.Token) {
	p.parser.SetInputStream(&documentTokenStream{
		CommonTokenStream: tokens, budget: budget, maxIndex: nestingLimit(tokens.GetAllTokens()),
	})
	defer func() {
		if failure := recover(); failure != nil {
			limit, ok := failure.(documentLimit)
			if !ok {
				panic(failure)
			}
			budget.limited = true
			at = limit.token
			for ctx := p.parser.GetParserRuleContext(); ctx != nil; {
				if enclosing, ok := ctx.(gen.IProgramContext); ok {
					program = enclosing
					return
				}
				ctx, _ = ctx.GetParent().(antlr.ParserRuleContext)
			}
		}
	}()
	root := p.parser.Start_().(*gen.StartContext)
	return root.Program(), nil
}

func nestingLimit(tokens []antlr.Token) int {
	var stack []int
	var previous int
	for _, tok := range tokens {
		kind := tok.GetTokenType()
		if tok.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		if len(stack) != 0 && stack[len(stack)-1] == kind {
			stack = stack[:len(stack)-1]
			previous = kind
			continue
		}
		switch kind {
		case gen.MangleLexerLPAREN:
			stack = append(stack, gen.MangleLexerRPAREN)
		case gen.MangleLexerLBRACKET:
			stack = append(stack, gen.MangleLexerRBRACKET)
		case gen.MangleLexerLESS:
			if previous == gen.MangleLexerDOT_TYPE {
				stack = append(stack, gen.MangleLexerGREATER)
			}
		case gen.MangleLexerBOXMINUS, gen.MangleLexerBOXPLUS:
			stack = append(stack, gen.MangleLexerRBRACKET)
		case gen.MangleLexerLBRACE:
			stack = append(stack, gen.MangleLexerRBRACE)
		}
		previous = kind
		if len(stack) > maxDocumentNesting {
			return tok.GetTokenIndex()
		}
	}
	return -1
}
