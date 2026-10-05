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
	"fmt"
	"slices"
	"strings"

	"github.com/bufbuild/buf/private/buf/bufformat"
	"github.com/bufbuild/protocompile/experimental/parser"
	"github.com/bufbuild/protocompile/experimental/report"
	"github.com/bufbuild/protocompile/experimental/source"
	"go.lsp.dev/protocol"
	"znkr.io/diff"
	"znkr.io/diff/textdiff"
)

// formattingEdit is an edit that formatting a file makes.
type formattingEdit struct {
	protocol.TextEdit

	// whitespaceOnly is whether the edit changes only whitespace, rather than
	// moving or rewriting any tokens. The text is compared with all whitespace
	// removed, which formatting never needs to tell apart from separated
	// tokens: it adds and removes whitespace but never joins two tokens.
	whitespaceOnly bool
}

// formatFileEdits formats file and returns the line-granular edits that turn
// its text into the formatted text.
func formatFileEdits(file *file) ([]formattingEdit, error) {
	oldText := file.file.Text()
	// We only use the diagnostic count to decide whether to fail, so suppress
	// warnings at the source rather than generating them just to ignore.
	r := &report.Report{Options: report.Options{SuppressWarnings: true}}
	parsed, ok := parser.Parse(file.uri.FsPath(), source.NewFile(file.uri.FsPath(), oldText), r)
	if !ok {
		return nil, fmt.Errorf("cannot format file: %d parse error(s)", len(r.Diagnostics))
	}
	var out strings.Builder
	if err := bufformat.FormatFile(&out, parsed); err != nil {
		return nil, fmt.Errorf("format failed: %w", err)
	}
	newText := out.String()
	oldLineOffsets := lineOffsets(oldText)
	newLineOffsets := lineOffsets(newText)
	var edits []formattingEdit
	for _, hunk := range textdiff.Hunks(oldText, newText, diff.Context(0)) {
		start, end := oldLineOffsets[hunk.LineNoX], oldLineOffsets[hunk.EndLineNoX]
		replacement := newText[newLineOffsets[hunk.LineNoY]:newLineOffsets[hunk.EndLineNoY]]
		edits = append(edits, formattingEdit{
			TextEdit: protocol.TextEdit{
				Range:   reportSpanToProtocolRange(file.file.Span(start, end)),
				NewText: replacement,
			},
			whitespaceOnly: withoutWhitespace(oldText[start:end]) == withoutWhitespace(replacement),
		})
	}
	return edits, nil
}

// withoutWhitespace returns text with all of its whitespace removed.
func withoutWhitespace(text string) string {
	return strings.Join(strings.Fields(text), "")
}

// rangeFormattingEdits returns the edits of formatting a file that apply to
// formatting selection.
//
// Edits that change only whitespace are independent, so those that intersect
// the selection apply alone. The others may be halves of a move, as when
// formatting sorts imports into an insertion and a deletion, and applying one
// half would drop or duplicate a declaration; so if the selection intersects
// any of them, all of them apply.
func rangeFormattingEdits(edits []formattingEdit, selection protocol.Range) []protocol.TextEdit {
	applyRewrites := slices.ContainsFunc(edits, func(edit formattingEdit) bool {
		return !edit.whitespaceOnly && editIntersectsRange(edit.Range, selection)
	})
	var selected []protocol.TextEdit
	for _, edit := range edits {
		apply := applyRewrites
		if edit.whitespaceOnly {
			apply = editIntersectsRange(edit.Range, selection)
		}
		if apply {
			selected = append(selected, edit.TextEdit)
		}
	}
	return selected
}

// lineOffsets returns the byte offset of the start of each line in text,
// followed by len(text).
func lineOffsets(text string) []int {
	offsets := []int{0}
	for i := range len(text) {
		if text[i] == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	if offsets[len(offsets)-1] != len(text) {
		offsets = append(offsets, len(text))
	}
	return offsets
}

// editIntersectsRange reports whether an edit of editRange changes text
// within selection.
//
// Ranges that only touch do not intersect, so an edit that ends at the start
// of the selection's first line is excluded. An insertion intersects a
// selection that contains or touches it, and an empty selection intersects an
// edit that contains or touches it.
func editIntersectsRange(editRange, selection protocol.Range) bool {
	if editRange.Start == editRange.End || selection.Start == selection.End {
		return !positionLess(selection.End, editRange.Start) && !positionLess(editRange.End, selection.Start)
	}
	return positionLess(editRange.Start, selection.End) && positionLess(selection.Start, editRange.End)
}

// positionLess reports whether a is before b.
func positionLess(a, b protocol.Position) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
}
