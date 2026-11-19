// Copyright 2020-2026 Buf Technologies, Inc.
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

package buflsp

import (
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/parser/gen"
	"github.com/antlr4-go/antlr/v4"
	"go.lsp.dev/protocol"
)

// getCELSignatureHelp returns the signatures of the function whose call's
// arguments the cursor is in, if the cursor is in a CEL expression.
func getCELSignatureHelp(
	file *file,
	position protocol.Position,
	celEnv *cel.Env,
) *protocol.SignatureHelp {
	byteOffset := positionToOffset(file, position)
	for _, symbol := range file.symbols {
		for _, exprInfo := range extractCELExpressions(file, symbol) {
			if byteOffset < exprInfo.span.Start || byteOffset >= exprInfo.span.End {
				continue
			}
			spans := newCELSourceSpans(exprInfo.literal)
			celOffset := spans.offset(byteOffset)
			if celOffset < 0 {
				// The cursor is on a quote. Only the closing quote, right after
				// the last byte of the expression, is in it.
				if len(spans) == 0 || spans[len(spans)-1].End != byteOffset {
					return nil
				}
				celOffset = len(exprInfo.expression)
			}
			return celSignatureHelp(exprInfo.celEnv(file, celEnv), exprInfo.expression, celOffset)
		}
	}
	return nil
}

// celSignatureHelp returns the signatures of the function whose call's
// arguments are open at offset in expression, with the overload the call
// resolved to active if the expression type-checks.
func celSignatureHelp(celEnv *cel.Env, expression string, offset int) *protocol.SignatureHelp {
	call, ok := celEnclosingCall(expression, offset)
	if !ok {
		return nil
	}

	// A call written with a dotted name is either a namespaced function, such
	// as math.abs, or a member function called on the names before it.
	funcs := celEnv.Functions()
	name := strings.Join(call.names, ".")
	funcDecl, ok := funcs[name]
	member := false
	if !ok || call.receiver {
		name = call.names[len(call.names)-1]
		funcDecl, ok = funcs[name]
		member = call.receiver || len(call.names) > 1
	}
	if !ok {
		return nil
	}
	signatures, overloadIDs := celSignatures(funcDecl, name, member)
	if len(signatures) == 0 {
		return nil
	}

	var active uint32
	if resolved := celResolvedOverloads(celEnv, expression, call.open); len(resolved) > 0 {
		if i := slices.IndexFunc(overloadIDs, func(id string) bool { return slices.Contains(resolved, id) }); i >= 0 {
			active = uint32(i)
		}
	}
	return &protocol.SignatureHelp{
		Signatures:      signatures,
		ActiveSignature: &active,
		ActiveParameter: protocol.NewNullable(call.arg),
	}
}

// celCallSite is a call whose argument list is open at the cursor.
type celCallSite struct {
	// names is the dotted name the call is written with, such as
	// ["math", "abs"] or ["this", "startsWith"].
	names []string
	// receiver reports whether the names follow a dot, as in
	// "a".startsWith(, making the call a member call on what precedes it.
	receiver bool
	// arg is the index of the argument the cursor is in.
	arg uint32
	// open is the byte offset of the parenthesis that opens the arguments.
	open int
}

// celEnclosingCall finds the innermost call whose argument list is open at
// offset in expression. It reads the tokens rather than the AST, so that it
// finds a call still being typed: one with no closing parenthesis, or an
// argument yet to be written after a comma.
func celEnclosingCall(expression string, offset int) (celCallSite, bool) {
	tokens := celLex(expression)
	// open holds each bracket open at offset, with the commas directly inside
	// it so far.
	type bracket struct {
		index  int
		commas uint32
	}
	var open []bracket
	for i, token := range tokens {
		if token.start >= offset {
			break
		}
		switch token.kind {
		case gen.CELLexerLPAREN, gen.CELLexerLBRACKET, gen.CELLexerLBRACE:
			open = append(open, bracket{index: i})
		case gen.CELLexerRPAREN, gen.CELLexerRPRACKET, gen.CELLexerRBRACE:
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		case gen.CELLexerCOMMA:
			if len(open) > 0 {
				open[len(open)-1].commas++
			}
		}
	}

	kind := func(i int) int {
		if i < 0 {
			return 0
		}
		return tokens[i].kind
	}
	isName := func(i int) bool {
		return kind(i) == gen.CELLexerIDENTIFIER || kind(i) == gen.CELLexerESC_IDENTIFIER
	}
	text := func(i int) string {
		return expression[tokens[i].start:tokens[i].end]
	}
	// Skip the lists, maps and parenthesized expressions the cursor is in, up
	// to the parenthesis that follows a function's name.
	for _, b := range slices.Backward(open) {
		i := b.index - 1
		if kind(b.index) != gen.CELLexerLPAREN || !isName(i) {
			continue
		}
		call := celCallSite{names: []string{text(i)}, arg: b.commas, open: tokens[b.index].start}
		for kind(i-1) == gen.CELLexerDOT {
			if !isName(i - 2) {
				call.receiver = true
				break
			}
			i -= 2
			call.names = append([]string{text(i)}, call.names...)
		}
		return call, true
	}
	return celCallSite{}, false
}

// celToken is a token of a CEL expression, with the byte range of its text.
type celToken struct {
	kind       int
	start, end int
}

// celLex returns the tokens of expression, leaving out whitespace and
// comments. Lexing does not need the expression to parse.
func celLex(expression string) []celToken {
	// ANTLR measures positions in runes; record the byte offset of each.
	runeBytes := make([]int, 0, len(expression)+1)
	for i := range expression {
		runeBytes = append(runeBytes, i)
	}
	runeBytes = append(runeBytes, len(expression))

	lexer := gen.NewCELLexer(antlr.NewInputStream(expression))
	lexer.RemoveErrorListeners()
	var tokens []celToken
	for {
		token := lexer.NextToken()
		switch token.GetTokenType() {
		case antlr.TokenEOF:
			return tokens
		case gen.CELLexerWHITESPACE, gen.CELLexerCOMMENT:
			continue
		}
		tokens = append(tokens, celToken{
			kind:  token.GetTokenType(),
			start: runeBytes[token.GetStart()],
			end:   runeBytes[token.GetStop()+1],
		})
	}
}

// celResolvedOverloads returns the IDs of the overloads that the call whose
// argument list opens at the byte offset open in expression resolved to, or
// nil if the expression does not type-check.
func celResolvedOverloads(celEnv *cel.Env, expression string, open int) []string {
	checked, issues := celEnv.Compile(expression)
	if issues.Err() != nil {
		return nil
	}
	typed := checked.NativeRep()
	var ids []string
	ast.PreOrderVisit(typed.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if e.Kind() != ast.CallKind {
			return
		}
		// A call is located at the parenthesis that opens its arguments.
		r, ok := typed.SourceInfo().GetOffsetRange(e.ID())
		if ok && celRuneOffsetToByteOffset(expression, r.Start) == open {
			ids = typed.ReferenceMap()[e.ID()].OverloadIDs
		}
	}))
	return ids
}

// celSignatures returns the signatures of the overloads of funcDecl that are
// member functions, if member is true, or global ones otherwise, with the ID
// of the overload each documents.
func celSignatures(funcDecl *decls.FunctionDecl, name string, member bool) ([]protocol.SignatureInformation, []string) {
	doc := funcDecl.Documentation()
	if doc == nil {
		return nil, nil
	}
	var signatures []protocol.SignatureInformation
	var ids []string
	for _, child := range doc.Children {
		// A member signature names the receiver's type before the function, as
		// in "string.matches(string) -> bool", and a global one starts with
		// the name, as in "matches(string, string) -> bool".
		if member && !strings.Contains(child.Signature, "."+name+"(") ||
			!member && !strings.HasPrefix(child.Signature, name+"(") {
			continue
		}
		signature := protocol.SignatureInformation{
			Label:      child.Signature,
			Parameters: celSignatureParameters(child.Signature, name),
		}
		if child.Description != "" {
			signature.Documentation = protocol.String(child.Description)
		}
		signatures = append(signatures, signature)
		ids = append(ids, child.Name)
	}
	return signatures, ids
}

// celSignatureParameters returns the parameters of the function name in
// signature, a label such as "string.substring(int, int) -> string", as the
// offsets of each in it.
func celSignatureParameters(signature, name string) []protocol.ParameterInformation {
	_, rest, ok := strings.Cut(signature, name+"(")
	if !ok {
		return nil
	}
	var params []protocol.ParameterInformation
	from := len(signature) - len(rest)
	add := func(to int) {
		param := signature[from:to]
		trimmed := strings.TrimSpace(param)
		if trimmed == "" {
			return
		}
		start := from + strings.Index(param, trimmed)
		params = append(params, protocol.ParameterInformation{
			Label: protocol.ParameterInformationLabelTuple{uint32(start), uint32(start + len(trimmed))},
		})
	}
	// Parameter types have parentheses of their own, as in list(int).
	depth := 0
	for i := from; i < len(signature); i++ {
		switch signature[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				add(i)
				return params
			}
			depth--
		case ',':
			if depth == 0 {
				add(i)
				from = i + 1
			}
		}
	}
	return nil
}
