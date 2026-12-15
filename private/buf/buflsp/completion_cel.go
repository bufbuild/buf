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

// This file implements CEL expression completion support for the LSP.
// CEL expressions appear in protovalidate (buf.validate) options.

package buflsp

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"github.com/bufbuild/protocompile/experimental/ast/predeclared"
	"github.com/bufbuild/protocompile/experimental/ir"
	"github.com/bufbuild/protocompile/experimental/seq"
	"go.lsp.dev/protocol"
)

var celKeywords = []string{"true", "false", "null", "this", "rule", "rules", "now"}

var celVariableDetails = map[string]string{
	"this":  "protovalidate: current message or field",
	"rule":  "protovalidate: value of the predefined rule",
	"rules": "protovalidate: rules message the predefined rule extends",
	"now":   "protovalidate: current evaluation timestamp",
}

// getCELCompletionItems returns completion items if the cursor is inside a CEL expression.
// Returns nil if the position is not inside a CEL expression.
func getCELCompletionItems(
	file *file,
	position protocol.Position,
	celEnv *cel.Env,
) []protocol.CompletionItem {
	byteOffset := positionToOffset(file, position)

	for _, symbol := range file.symbols {
		for _, exprInfo := range extractCELExpressions(file, symbol) {
			if byteOffset < exprInfo.span.Start || byteOffset >= exprInfo.span.End {
				continue
			}

			celOffset := newCELSourceSpans(exprInfo.literal).offset(byteOffset)
			if celOffset < 0 {
				// Cursor is at the closing quote or inside an empty string literal;
				// treat as end-of-expression for completion purposes.
				celOffset = len(exprInfo.expression)
			}
			if celOffset > len(exprInfo.expression) {
				continue
			}

			celContent := exprInfo.expression[:celOffset]

			// If the cursor is surrounded by identifier characters on both sides,
			// it is placed inside an existing token — do not offer completions.
			// Checking both sides avoids suppressing completions at the start of
			// an expression (where celContent is empty) when the next char happens
			// to be an identifier (e.g. cursor before "this.").
			if celOffset < len(exprInfo.expression) && len(celContent) > 0 {
				next := exprInfo.expression[celOffset]
				prev := celContent[len(celContent)-1]
				if celIsIdentChar(next) && celIsIdentChar(prev) {
					return nil
				}
			}

			exprCELEnv := exprInfo.celEnv(file, celEnv)

			// Strip comprehension bodies, then has() arguments.
			layers, memberAccessContent := celEnclosingComprehensions(celContent)

			// has() macro argument context: strip "has(" so the inner select
			// expression is handled by the regular member access path below.
			// E.g. "has(this.f" → memberAccessContent = "this.f".
			if innerContent, inHasArg := celParseHasArg(memberAccessContent); inHasArg {
				memberAccessContent = innerContent
			}

			// Member access context: cursor immediately after a dot or typing
			// a member name. Handles both "this." and "this.ci" (prefix "ci").
			if receiverExpr, memberPrefix, ok := celParseMemberAccess(memberAccessContent); ok {
				var items []protocol.CompletionItem
				receiverCELType := celTypeInLayers(exprCELEnv, layers, receiverExpr)
				if receiverCELType == nil {
					receiverCELType = celIRExprType(exprInfo, layers, receiverExpr)
				}
				// Take message fields from the IR, which has their documentation.
				if messageType := celMessageIRType(file, receiverCELType); !messageType.IsZero() {
					items = append(items, celProtoFieldCompletionItems(messageType)...)
				}
				items = append(items, celMemberCompletionItems(exprCELEnv, receiverCELType)...)
				if celIsListOrMap(receiverCELType) {
					items = append(items, celMemberMacroCompletionItems()...)
				}
				return celFilterByPrefix(items, memberPrefix)
			}

			// Extract the identifier prefix being typed at the end of celContent
			// so that operator context detection works on the preceding content.
			prefix := celCurrentPrefix(celContent)
			contentBeforePrefix := celContent[:len(celContent)-len(prefix)]

			// Detect unary NOT or binary operator context to narrow expected type.
			var expectedType *types.Type
			trimmed := strings.TrimRight(contentBeforePrefix, " \t\r\n")
			if strings.HasSuffix(trimmed, "!") {
				// After logical NOT, the operand must be bool.
				expectedType = types.BoolType
			} else {
				expectedType = celExpectedTypeAfterOperator(contentBeforePrefix, exprCELEnv)
			}

			var items []protocol.CompletionItem
			items = append(items, celGlobalCompletionItems(exprCELEnv, expectedType)...)
			items = append(items, celMacroCompletionItems(exprCELEnv)...)
			items = append(items, celKeywordCompletionItems(exprCELEnv, expectedType)...)
			return celFilterByPrefix(items, prefix)
		}
	}

	return nil
}

// celParseMemberAccess detects if celContent is in a member access context:
// either right after a dot ("this.") or typing a member name ("this.ci").
// Returns the receiver expression, the typed prefix (possibly empty), and ok=true.
// Examples:
//   - "this."                        → ("this", "", true)
//   - "this.ci"                      → ("this", "ci", true)
//   - "this.create_time < this.up"   → ("this", "up", true)
//   - "size("                        → ("", "", false)
//   - "si"                           → ("", "", false)
func celParseMemberAccess(celContent string) (receiverExpr, memberPrefix string, ok bool) {
	// Peel off the identifier being typed at the end of celContent.
	wordStart := len(celContent)
	for wordStart > 0 && celIsIdentChar(celContent[wordStart-1]) {
		wordStart--
	}
	beforeWord := celContent[:wordStart]
	prefix := celContent[wordStart:]

	// Member access requires a dot immediately before the current word (or cursor).
	trimmed := strings.TrimRight(beforeWord, " \t\r\n")
	if len(trimmed) == 0 || trimmed[len(trimmed)-1] != '.' {
		return "", "", false
	}

	// Extract just the receiver expression before the dot by scanning backwards.
	// The receiver can contain identifiers, dots (chained access), balanced brackets,
	// and balanced parens (function calls). Operators and other tokens are boundaries.
	receiver := celExtractReceiver(trimmed[:len(trimmed)-1])
	if receiver == "" {
		return "", "", false
	}
	return receiver, prefix, true
}

// celExtractReceiver scans backwards from the end of s to extract the receiver
// expression for a member access. It handles dot chains (this.field), bracket
// indexing (this.items[0]), and function calls (size(x)). Stops at operator
// boundaries, commas, and unbalanced punctuation.
//
// String literals inside bracket expressions (e.g. this.items["key with spaces"])
// are not parsed; the scanner treats bracket contents as raw bytes.
func celExtractReceiver(s string) string {
	s = strings.TrimRight(s, " \t\r\n")
	if s == "" {
		return ""
	}
	i := len(s)
	for i > 0 {
		c := s[i-1]
		switch {
		case celIsIdentChar(c):
			for i > 0 && celIsIdentChar(s[i-1]) {
				i--
			}
		case c == '.':
			i--
		case c == ']':
			var ok bool
			if i, ok = celScanBalanced(s, i, '[', ']'); !ok {
				return ""
			}
		case c == ')':
			var ok bool
			if i, ok = celScanBalanced(s, i, '(', ')'); !ok {
				return ""
			}
			// Include the function name before '('.
			for i > 0 && celIsIdentChar(s[i-1]) {
				i--
			}
		default:
			// Strip leading whitespace that may sit between the operator
			// boundary and the start of the receiver expression.
			return strings.TrimLeft(s[i:], " \t\r\n")
		}
	}
	return s[i:]
}

// celOpeningQuote returns the index of the unescaped quote that opens the
// string literal closed by the quote at s[end], or -1.
func celOpeningQuote(s string, end int) int {
	for start := end; ; {
		start = strings.LastIndexByte(s[:start], s[end])
		backslashes := 0
		for start-backslashes > 0 && s[start-backslashes-1] == '\\' {
			backslashes++
		}
		if start < 0 || backslashes%2 == 0 {
			return start
		}
	}
}

// celScanBalanced scans backwards from position i in s to find the matching
// open delimiter for the closing delimiter at s[i-1]. Returns the new position
// and true on success, or (0, false) if the delimiters are unbalanced.
func celScanBalanced(s string, i int, open, closeDelim byte) (int, bool) {
	depth := 1
	i--
	for i > 0 && depth > 0 {
		switch s[i-1] {
		case closeDelim:
			depth++
		case open:
			depth--
		case '"', '\'':
			if quoteStart := celOpeningQuote(s, i-1); quoteStart >= 0 {
				i = quoteStart + 1
			}
		}
		i--
	}
	if depth != 0 {
		return 0, false
	}
	return i, true
}

// celParseHasArg detects if the cursor is inside the argument of a has() macro call.
// The has() macro takes a single select expression: has(receiver.field).
// Returns the content after the last unqualified "has(" when the cursor is still
// within the argument (i.e. no closing paren or comma has been written yet).
// "Unqualified" means has( is not preceded by an identifier character or dot —
// which would make it a method call (e.g. "foo.has(") rather than the macro.
// Examples:
//   - "has(this."    → ("this.", true)
//   - "has(this.f"   → ("this.f", true)
//   - "!has(this.f"  → ("this.f", true)
//   - "has(this.f)"  → ("", false)  — already closed
//   - "foo.has(this." → ("", false)  — method call, not the macro
func celParseHasArg(celContent string) (innerContent string, ok bool) {
	idx := strings.LastIndex(celContent, "has(")
	if idx < 0 {
		return "", false
	}
	// Reject method calls: "expr.has(" or "ident.has(" — the char before "has(" is a
	// dot or identifier character, indicating this is a method call, not the macro.
	if idx > 0 && (celIsIdentChar(celContent[idx-1]) || celContent[idx-1] == '.') {
		return "", false
	}
	inner := celContent[idx+4:]
	// If we have already passed a closing paren or argument separator, we are
	// no longer inside the has() argument.
	if strings.ContainsAny(inner, "),") {
		return "", false
	}
	return inner, true
}

// celIteratorMacros are the CEL comprehension macros that bind an iteration variable.
var celIteratorMacros = []string{"all", "exists", "exists_one", "filter", "map"}

// celEnclosingComprehensions returns the comprehension macro calls whose bodies
// contain the end of celContent, outermost first, and the content of the
// innermost body, or celContent if there are none. The range of each is the
// receiver of its macro, so in "list.map(x, x.name).all(y, y." it is the whole
// map call.
func celEnclosingComprehensions(celContent string) ([]celComprehensionLayer, string) {
	type openParen struct {
		index, comma int
	}
	var parens []openParen
	var quote byte
	for i := 0; i < len(celContent); i++ {
		switch c := celContent[i]; {
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			parens = append(parens, openParen{index: i, comma: -1})
		case c == ')':
			if len(parens) > 0 {
				parens = parens[:len(parens)-1]
			}
		case c == ',':
			if n := len(parens); n > 0 && parens[n-1].comma < 0 {
				parens[n-1].comma = i
			}
		}
	}
	var layers []celComprehensionLayer
	body := celContent
	for _, paren := range parens {
		beforeParen := celContent[:paren.index]
		macroIndex := slices.IndexFunc(celIteratorMacros, func(macro string) bool {
			return strings.HasSuffix(beforeParen, "."+macro)
		})
		if macroIndex < 0 || paren.comma < 0 {
			continue
		}
		iterVar := strings.TrimSpace(celContent[paren.index+1 : paren.comma])
		if iterVar == "" || celCurrentPrefix(iterVar) != iterVar {
			continue
		}
		dot := len(beforeParen) - len(celIteratorMacros[macroIndex]) - 1
		layers = append(layers, celComprehensionLayer{
			rangeExpr: celExtractReceiver(celContent[:dot]),
			iterVar:   iterVar,
		})
		body = strings.TrimLeft(celContent[paren.comma+1:], " \t\r\n")
	}
	return layers, body
}

// celCurrentPrefix extracts the identifier being typed at the end of celContent.
// Returns an empty string if celContent ends with a non-identifier character.
func celCurrentPrefix(celContent string) string {
	i := len(celContent)
	for i > 0 && celIsIdentChar(celContent[i-1]) {
		i--
	}
	return celContent[i:]
}

// celFilterByPrefix filters completion items to those whose label starts with prefix.
// Returns the full list unchanged when prefix is empty.
func celFilterByPrefix(items []protocol.CompletionItem, prefix string) []protocol.CompletionItem {
	if prefix == "" {
		return items
	}
	filtered := make([]protocol.CompletionItem, 0, len(items))
	for _, item := range items {
		if strings.HasPrefix(item.Label, prefix) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// celProtoTypeToExprType maps a proto ir.Type to the corresponding CEL *types.Type.
// Returns nil if the type cannot be mapped.
func celProtoTypeToExprType(irType ir.Type) *types.Type {
	if irType.IsZero() {
		return nil
	}
	if irType.IsMessage() {
		return types.NewObjectType(string(irType.FullName()))
	}
	if irType.IsEnum() {
		return types.IntType // enums are integers in CEL
	}
	if !irType.IsPredeclared() {
		return nil
	}
	switch irType.Predeclared() {
	case predeclared.Bool:
		return types.BoolType
	case predeclared.String:
		return types.StringType
	case predeclared.Bytes:
		return types.BytesType
	case predeclared.Float, predeclared.Double:
		return types.DoubleType
	case predeclared.UInt32, predeclared.UInt64, predeclared.Fixed32, predeclared.Fixed64:
		return types.UintType
	case predeclared.Int32, predeclared.Int64,
		predeclared.SInt32, predeclared.SInt64,
		predeclared.SFixed32, predeclared.SFixed64:
		return types.IntType
	default:
		return nil
	}
}

// celMapEntryToCELType converts a map-entry ir.Type to the corresponding CEL map type.
// Map fields in proto are represented internally as repeated MapEntry messages;
// this function extracts the key and value types to produce a CEL map type.
// Returns nil if irType is not a valid map entry.
func celMapEntryToCELType(irType ir.Type) *types.Type {
	if irType.IsZero() || !irType.IsMessage() || !irType.IsMapEntry() {
		return nil
	}
	keyMember, valueMember := irType.EntryFields()
	if keyMember.IsZero() || valueMember.IsZero() {
		return nil
	}
	keyType := celProtoTypeToExprType(keyMember.Element())
	valueType := celProtoTypeToExprType(valueMember.Element())
	if keyType == nil || valueType == nil {
		return nil
	}
	return types.NewMapType(keyType, valueType)
}

// celProtoFieldCompletionItems returns completion items for the fields of a proto message type.
func celProtoFieldCompletionItems(irType ir.Type) []protocol.CompletionItem {
	if irType.IsZero() || !irType.IsMessage() {
		return nil
	}
	var items []protocol.CompletionItem
	for member := range seq.Values(irType.Members()) {
		if member.IsSynthetic() || member.IsZero() {
			continue
		}
		fieldType := member.Element()
		detail := ""
		if !fieldType.IsZero() {
			detail = string(fieldType.FullName())
		}
		_, isDeprecated := member.Deprecated().AsBool()
		var documentation protocol.InlayHintTooltip
		if doc := leadingDocComments(member.AST()); doc != "" {
			documentation = &protocol.MarkupContent{
				Kind:  protocol.MarkupKindMarkdown,
				Value: doc,
			}
		}
		items = append(items, protocol.CompletionItem{
			Label:         member.Name(),
			Kind:          protocol.CompletionItemKindField,
			Detail:        newOptionalNonZero(detail),
			Documentation: documentation,
			Deprecated:    newOptionalNonZero(isDeprecated),
		})
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int {
		return cmp.Compare(a.Label, b.Label)
	})
	return items
}

// celBinaryOperatorSymbols returns a map from display symbol (e.g. "&&") to
// cel-go internal name (e.g. "_&&_") for all binary operators in the environment.
func celBinaryOperatorSymbols(celEnv *cel.Env) map[string]string {
	result := make(map[string]string)
	for name := range celEnv.Functions() {
		display, ok := operators.FindReverseBinaryOperator(name)
		if ok && display != "" {
			if _, exists := result[display]; !exists {
				result[display] = name
			}
		}
	}
	return result
}

// celExpectedTypeAfterOperator checks if celContent ends with a binary operator and
// returns the expected type for the right-hand operand. Returns nil if no binary
// operator context is detected or the expected type cannot be determined.
func celExpectedTypeAfterOperator(celContent string, celEnv *cel.Env) *types.Type {
	before := strings.TrimRight(celContent, " \t\r\n")
	if before == "" {
		return nil
	}

	opSymbols := celBinaryOperatorSymbols(celEnv)

	// Sort display symbols longest-first so multi-character operators (e.g. "&&")
	// are matched before single-character ones (e.g. ">").
	symbols := make([]string, 0, len(opSymbols))
	for sym := range opSymbols {
		symbols = append(symbols, sym)
	}
	slices.SortFunc(symbols, func(a, b string) int {
		return cmp.Compare(len(b), len(a))
	})

	// Find the binary operator at the end of the trimmed content.
	var celOp, leftExpr string
	for _, sym := range symbols {
		if strings.HasSuffix(before, sym) {
			candidate := strings.TrimRight(before[:len(before)-len(sym)], " \t\r\n")
			if candidate == "" {
				continue
			}
			celOp = opSymbols[sym]
			leftExpr = candidate
			break
		}
	}
	if celOp == "" {
		return nil
	}

	// Compile the left-hand expression to determine its type.
	leftAst, iss := celEnv.Compile(leftExpr)
	if iss.Err() != nil {
		return nil
	}
	leftType := leftAst.OutputType()

	// Find operator overloads accepting leftType and collect the expected right-hand types.
	fn, ok := celEnv.Functions()[celOp]
	if !ok {
		return nil
	}

	rightTypes := make(map[string]*types.Type)
	for _, o := range fn.OverloadDecls() {
		args := o.ArgTypes()
		if len(args) != 2 {
			continue
		}
		if !args[0].IsAssignableType(leftType) && !leftType.IsAssignableType(args[0]) {
			continue
		}
		right := args[1]
		if celIsTypeParam(right) {
			right = leftType
		}
		rightTypes[right.String()] = right
	}

	// Only narrow the type if there is exactly one expected type.
	if len(rightTypes) == 1 {
		for _, t := range rightTypes {
			return t
		}
	}
	return nil
}

// celIsTypeParam returns true if t is a type parameter (e.g. <A>).
func celIsTypeParam(t *types.Type) bool {
	s := t.String()
	return strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">")
}

// celTypeMatches returns true if resultType is compatible with expectedType.
// If expectedType is nil, all types match.
func celTypeMatches(expectedType, resultType *types.Type) bool {
	if expectedType == nil {
		return true
	}
	return expectedType.IsAssignableType(resultType)
}

// celMemberCompletionItems returns completion items for member (receiver-style) functions.
// If receiverType is non-nil, only functions whose first argument is assignable from
// receiverType are included. If nil, all member functions are returned.
func celMemberCompletionItems(celEnv *cel.Env, receiverType *types.Type) []protocol.CompletionItem {
	var items []protocol.CompletionItem
	for name, fn := range celEnv.Functions() {
		if celIsOperatorOrInternal(name) {
			continue
		}

		var matchingOverloads []*decls.OverloadDecl
		for _, o := range fn.OverloadDecls() {
			if !o.IsMemberFunction() {
				continue
			}
			if receiverType != nil && len(o.ArgTypes()) > 0 {
				recvType := o.ArgTypes()[0]
				if !recvType.IsAssignableType(receiverType) {
					continue
				}
			}
			matchingOverloads = append(matchingOverloads, o)
		}
		if len(matchingOverloads) == 0 {
			continue
		}

		items = append(items, protocol.CompletionItem{
			Label:            name,
			Kind:             protocol.CompletionItemKindMethod,
			Detail:           newOptionalNonZero(celFormatOverloadSignature(fn.Name(), matchingOverloads[0])),
			Documentation:    protocol.String(fn.Description()),
			InsertText:       newOptionalNonZero(name + "($1)"),
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		})
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int {
		return cmp.Compare(a.Label, b.Label)
	})
	return items
}

// celMemberMacroCompletionItems returns completion items for CEL comprehension macros
// (all, exists, filter, map, exists_one) invoked in member-access style on list and
// map receivers (e.g. myList.filter(x, pred)). These macros are not regular functions
// in cel-go's function registry, so celMemberCompletionItems does not include them.
func celMemberMacroCompletionItems() []protocol.CompletionItem {
	items := make([]protocol.CompletionItem, 0, len(celIteratorMacros))
	for _, name := range celIteratorMacros {
		items = append(items, protocol.CompletionItem{
			Label:            name,
			Kind:             protocol.CompletionItemKindMethod,
			Detail:           protocol.NewOptional("macro"),
			InsertText:       newOptionalNonZero(name + "($1, $2)"),
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		})
	}
	return items
}

// celGlobalCompletionItems returns completion items for global (non-receiver) functions
// and type conversions. If expectedType is non-nil, only functions that can return a
// compatible type are included.
func celGlobalCompletionItems(celEnv *cel.Env, expectedType *types.Type) []protocol.CompletionItem {
	var items []protocol.CompletionItem
	for name, fn := range celEnv.Functions() {
		if celIsOperatorOrInternal(name) {
			continue
		}

		hasMatchingGlobal := false
		for _, o := range fn.OverloadDecls() {
			if o.IsMemberFunction() {
				continue
			}
			if celTypeMatches(expectedType, o.ResultType()) {
				hasMatchingGlobal = true
				break
			}
		}
		if !hasMatchingGlobal {
			continue
		}

		items = append(items, protocol.CompletionItem{
			Label:            name,
			Kind:             protocol.CompletionItemKindFunction,
			Detail:           newOptionalNonZero(celGlobalFunctionDetail(fn)),
			Documentation:    protocol.String(fn.Description()),
			InsertText:       newOptionalNonZero(name + "($1)"),
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		})
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int {
		return cmp.Compare(a.Label, b.Label)
	})
	return items
}

// celMacroCompletionItems returns completion items for CEL macros derived from
// cel-go's env.Macros(). Macros are not filtered by expectedType since they do
// not carry return type information in cel-go.
func celMacroCompletionItems(celEnv *cel.Env) []protocol.CompletionItem {
	seen := make(map[string]bool)
	var items []protocol.CompletionItem
	for _, m := range celEnv.Macros() {
		name := m.Function()
		if seen[name] {
			continue
		}
		seen[name] = true
		// Skip macros whose function name is an operator display symbol.
		// The "in" membership operator is registered as a CEL macro but is
		// an infix binary operator ("value in list"), not a callable function.
		if _, ok := operators.Find(name); ok {
			continue
		}

		items = append(items, protocol.CompletionItem{
			Label:            name,
			Kind:             protocol.CompletionItemKindFunction,
			Detail:           protocol.NewOptional("macro"),
			InsertText:       newOptionalNonZero(name + "($1)"),
			InsertTextFormat: protocol.InsertTextFormatSnippet,
		})
	}
	slices.SortFunc(items, func(a, b protocol.CompletionItem) int {
		return cmp.Compare(a.Label, b.Label)
	})
	return items
}

// celKeywordCompletionItems returns completion items for CEL literal keywords and
// the protovalidate variables declared in celEnv. If expectedType is non-nil, only
// keywords whose compiled type is compatible with it are included.
func celKeywordCompletionItems(celEnv *cel.Env, expectedType *types.Type) []protocol.CompletionItem {
	var items []protocol.CompletionItem
	for _, kw := range celKeywords {
		variableDetail, isVariable := celVariableDetails[kw]
		ast, iss := celEnv.Compile(kw)
		if iss.Err() != nil {
			if kw == "this" && expectedType == nil {
				items = append(items, protocol.CompletionItem{
					Label:  kw,
					Kind:   protocol.CompletionItemKindVariable,
					Detail: protocol.NewOptional(variableDetail),
				})
			}
			continue
		}
		kwType := ast.OutputType()
		if !celTypeMatches(expectedType, kwType) {
			continue
		}
		kind := protocol.CompletionItemKindKeyword
		detail := kwType.String()
		if isVariable {
			kind = protocol.CompletionItemKindVariable
			detail = variableDetail
		}
		items = append(items, protocol.CompletionItem{
			Label:  kw,
			Kind:   kind,
			Detail: newOptionalNonZero(detail),
		})
	}
	return items
}

// celIsOperatorOrInternal returns true if name represents an operator or internal
// function that should not appear as a user-visible completion item.
func celIsOperatorOrInternal(name string) bool {
	// Check internal operator names (e.g. "@in", "_&&_").
	if _, ok := operators.FindReverse(name); ok {
		return true
	}
	// Check operator display names (e.g. "in"). Some CEL environments register
	// the in operator under its display name as well as its internal "@in" name.
	if _, ok := operators.Find(name); ok {
		return true
	}
	return strings.HasPrefix(name, "@") || strings.HasPrefix(name, "_")
}

// celGlobalFunctionDetail returns a short detail string for the first global
// (non-member) overload of fn.
func celGlobalFunctionDetail(fn *decls.FunctionDecl) string {
	for _, o := range fn.OverloadDecls() {
		if o.IsMemberFunction() {
			continue
		}
		return celFormatOverloadSignature(fn.Name(), o)
	}
	return ""
}

// celFormatOverloadSignature formats a single overload as "name(args...) -> result".
// For member functions, the format is "receiver.name(args...) -> result".
func celFormatOverloadSignature(name string, o *decls.OverloadDecl) string {
	args := o.ArgTypes()
	var parts []string
	start := 0
	prefix := ""
	if o.IsMemberFunction() && len(args) > 0 {
		prefix = args[0].String() + "."
		start = 1
	}
	for _, a := range args[start:] {
		parts = append(parts, a.String())
	}
	result := o.ResultType().String()
	return fmt.Sprintf("%s%s(%s) -> %s", prefix, name, strings.Join(parts, ", "), result)
}

// celComprehensionLayer is a comprehension the cursor is in the body of.
type celComprehensionLayer struct {
	rangeExpr string
	iterVar   string
}

// celIsListOrMap reports whether t is a CEL list or map type.
func celIsListOrMap(t *types.Type) bool {
	return t != nil && (t.Kind() == types.ListKind || t.Kind() == types.MapKind)
}

// celIRExprType returns the type of expr in the body of layers by walking the
// IR, or nil if it is not a path of fields and indexes from a protovalidate or
// iteration variable.
func celIRExprType(exprInfo celExpressionInfo, layers []celComprehensionLayer, expr string) *types.Type {
	return celMemberType(celIRExpr(exprInfo, layers, expr))
}

func celIRExpr(exprInfo celExpressionInfo, layers []celComprehensionLayer, expr string) (ir.Type, ir.Member) {
	expr = strings.TrimSpace(expr)
	root := celLeadingIdent(expr)
	if root == "" {
		return ir.Type{}, ir.Member{}
	}
	var irType ir.Type
	var member ir.Member
	i := len(layers) - 1
	for i >= 0 && layers[i].iterVar != root {
		i--
	}
	if i >= 0 {
		irType, member = celIRExpr(exprInfo, layers[:i], layers[i].rangeExpr)
		switch {
		case member.IsMap():
			key, _ := irType.EntryFields()
			irType = key.Element()
		case !member.IsRepeated():
			return ir.Type{}, ir.Member{}
		}
		member = ir.Member{}
	} else {
		irType, member = exprInfo.celVariable(root)
	}
	for rest := strings.TrimSpace(expr[len(root):]); rest != ""; rest = strings.TrimSpace(rest) {
		switch rest[0] {
		case '.':
			name := celLeadingIdent(strings.TrimSpace(rest[1:]))
			irType, member = celIRField(irType, member, name)
			rest = strings.TrimSpace(rest[1:])[len(name):]
		case '[':
			end := celClosingBracket(rest)
			switch {
			case end < 0:
				return ir.Type{}, ir.Member{}
			case member.IsMap():
				_, value := irType.EntryFields()
				irType = value.Element()
			case !member.IsRepeated():
				return ir.Type{}, ir.Member{}
			}
			member = ir.Member{}
			rest = rest[end+1:]
		default:
			return ir.Type{}, ir.Member{}
		}
		if irType.IsZero() {
			return ir.Type{}, ir.Member{}
		}
	}
	return irType, member
}

// celClosingBracket returns the index of the ']' that closes the '[' at the
// start of s, skipping string literals, or -1.
func celClosingBracket(s string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// celLeadingIdent returns the identifier at the start of s.
func celLeadingIdent(s string) string {
	end := 0
	for end < len(s) && celIsIdentChar(s[end]) {
		end++
	}
	return s[:end]
}

// celTypeInLayers returns the type of expr in the body of layers, or nil if it
// does not type-check. The environment does not declare iteration variables, so
// expr is checked nested in a map over each layer's range, as in
// `this.items.map(item, item.address)`.
func celTypeInLayers(env *cel.Env, layers []celComprehensionLayer, expr string) *types.Type {
	for _, layer := range slices.Backward(layers) {
		expr = "(" + layer.rangeExpr + ").map(" + layer.iterVar + ", " + expr + ")"
	}
	ast, issues := env.Compile(expr)
	if issues.Err() != nil {
		return nil
	}
	exprType := ast.OutputType()
	for range layers {
		if exprType.Kind() != types.ListKind {
			return nil
		}
		exprType = exprType.Parameters()[0]
	}
	return exprType
}
