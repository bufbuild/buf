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
	"strings"

	"github.com/bufbuild/buf/private/buf/bufformat"
	"github.com/bufbuild/protocompile/experimental/parser"
	"github.com/bufbuild/protocompile/experimental/report"
	"github.com/bufbuild/protocompile/experimental/source"
	"go.lsp.dev/protocol"
	"znkr.io/diff"
	"znkr.io/diff/textdiff"
)

// formattingEdits formats file and returns the line-granular edits that turn
// its text into the formatted text.
func formattingEdits(file *file) ([]protocol.TextEdit, error) {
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
	var edits []protocol.TextEdit
	for _, hunk := range textdiff.Hunks(oldText, newText, diff.Context(0)) {
		edits = append(edits, protocol.TextEdit{
			Range: reportSpanToProtocolRange(source.Span{
				File:  file.file,
				Start: oldLineOffsets[hunk.LineNoX],
				End:   oldLineOffsets[hunk.EndLineNoX],
			}),
			NewText: newText[newLineOffsets[hunk.LineNoY]:newLineOffsets[hunk.EndLineNoY]],
		})
	}
	return edits, nil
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
