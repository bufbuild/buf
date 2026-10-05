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

package buflsp_test

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/bufbuild/buf/private/buf/bufformat"
	"github.com/bufbuild/buf/private/pkg/storage"
	"github.com/bufbuild/buf/private/pkg/storage/storageos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
)

func TestFormatting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	tests := []struct {
		name           string
		protoFile      string
		expectNumEdits int
	}{
		{
			name:           "format_unformatted_file",
			protoFile:      "unformatted.proto",
			expectNumEdits: 8,
		},
		{
			name:           "format_already_formatted_file",
			protoFile:      "formatted.proto",
			expectNumEdits: 0,
		},
		{
			name:           "format_unicode_no_trailing_newline",
			protoFile:      "unicode_no_trailing_newline.proto",
			expectNumEdits: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			testProtoPath, err := filepath.Abs(filepath.Join("testdata/format", tt.protoFile))
			require.NoError(t, err)
			clientJSONConn, testURI := setupLSPServer(t, testProtoPath)
			var textEdits []protocol.TextEdit
			_, formatErr := clientJSONConn.Call(ctx, protocol.MethodTextDocumentFormatting, protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: testURI,
				},
			}, &textEdits)
			require.NoError(t, formatErr)
			assert.Len(t, textEdits, tt.expectNumEdits)
			original, err := os.ReadFile(testProtoPath)
			require.NoError(t, err)
			expectedFormatted := getExpectedFormattedContent(t, ctx, testProtoPath)
			assert.Equal(t, expectedFormatted, applyTextEdits(t, string(original), textEdits))
		})
	}
}

func TestRangeFormatting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	formatNested := strings.NewReplacer(
		"      string nested_field = 1;\n        uint32 nested_number = 2;\n",
		"    string nested_field = 1;\n    uint32 nested_number = 2;\n",
	)
	formatStatus := strings.NewReplacer("      STATUS_ACTIVE = 1;\n", "    STATUS_ACTIVE = 1;\n")
	// Sorting the imports of moved_import.proto is an insertion and a
	// deletion, which apply together or not at all.
	sortImports := strings.NewReplacer(
		"import \"acme/v1/zeta.proto\";\nimport \"acme/v1/alpha.proto\";\n",
		"import \"acme/v1/alpha.proto\";\nimport \"acme/v1/zeta.proto\";\n",
	)
	// Formatting the field changes only whitespace, inside the line as well as
	// before it, so it applies without the move.
	formatField := strings.NewReplacer("      string a=1;\n", "  string a = 1;\n")

	tests := []struct {
		name      string
		file      string // In testdata/format; nested.proto if empty.
		selection protocol.Range
		formats   []*strings.Replacer
		edits     int  // The number of edits, if not one per format.
		wholeFile bool // Whether formats are all that formatting the file does.
	}{
		{
			name:      "nested_message",
			selection: protocol.Range{Start: protocol.Position{Line: 7}, End: protocol.Position{Line: 11}},
			formats:   []*strings.Replacer{formatNested},
		},
		{
			name:      "single_line",
			selection: protocol.Range{Start: protocol.Position{Line: 16}, End: protocol.Position{Line: 16, Character: 10}},
			formats:   []*strings.Replacer{formatStatus},
		},
		{
			name:      "cursor_formats_whole_change",
			selection: protocol.Range{Start: protocol.Position{Line: 9, Character: 4}, End: protocol.Position{Line: 9, Character: 4}},
			formats:   []*strings.Replacer{formatNested},
		},
		{
			name:      "line_after_change",
			selection: protocol.Range{Start: protocol.Position{Line: 10}, End: protocol.Position{Line: 10, Character: 3}},
		},
		{
			name:      "formatted_lines",
			selection: protocol.Range{Start: protocol.Position{Line: 4}, End: protocol.Position{Line: 7}},
		},
		{
			name:      "whole_file",
			selection: protocol.Range{End: protocol.Position{Line: 21}},
			formats:   []*strings.Replacer{formatNested, formatStatus},
			wholeFile: true,
		},
		{
			name:      "moved_import_deletion",
			file:      "moved_import.proto",
			selection: protocol.Range{Start: protocol.Position{Line: 5}, End: protocol.Position{Line: 5, Character: 10}},
			formats:   []*strings.Replacer{sortImports},
			edits:     2,
		},
		{
			name:      "moved_import_insertion",
			file:      "moved_import.proto",
			selection: protocol.Range{Start: protocol.Position{Line: 4}, End: protocol.Position{Line: 4, Character: 10}},
			formats:   []*strings.Replacer{sortImports},
			edits:     2,
		},
		{
			name:      "whitespace_beside_move",
			file:      "moved_import.proto",
			selection: protocol.Range{Start: protocol.Position{Line: 8}, End: protocol.Position{Line: 8, Character: 10}},
			formats:   []*strings.Replacer{formatField},
		},
		{
			name:      "whole_file_with_move",
			file:      "moved_import.proto",
			selection: protocol.Range{End: protocol.Position{Line: 10}},
			formats:   []*strings.Replacer{sortImports, formatField},
			edits:     3,
			wholeFile: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			file := cmp.Or(tt.file, "nested.proto")
			testProtoPath, err := filepath.Abs(filepath.Join("testdata/format", file))
			require.NoError(t, err)
			original, err := os.ReadFile(testProtoPath)
			require.NoError(t, err)
			clientJSONConn, testURI := setupLSPServer(t, testProtoPath)
			var textEdits []protocol.TextEdit
			_, err = clientJSONConn.Call(ctx, protocol.MethodTextDocumentRangeFormatting, protocol.DocumentRangeFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: testURI},
				Range:        tt.selection,
			}, &textEdits)
			require.NoError(t, err)
			expected := string(original)
			for _, format := range tt.formats {
				expected = format.Replace(expected)
			}
			assert.Len(t, textEdits, cmp.Or(tt.edits, len(tt.formats)))
			assert.Equal(t, expected, applyTextEdits(t, string(original), textEdits))
			if tt.wholeFile {
				assert.Equal(t, getExpectedFormattedContent(t, ctx, testProtoPath), expected)
			}
		})
	}
}

func getExpectedFormattedContent(t *testing.T, ctx context.Context, protoPath string) string {
	t.Helper()
	dir := filepath.Dir(protoPath)
	bucket, err := storageos.NewProvider().NewReadWriteBucket(dir)
	require.NoError(t, err)
	formattedBucket, err := bufformat.FormatBucket(ctx, bucket)
	require.NoError(t, err)
	formatted, err := storage.ReadPath(ctx, formattedBucket, filepath.Base(protoPath))
	require.NoError(t, err)
	return string(formatted)
}

// applyTextEdits applies non-overlapping edits, whose positions are in UTF-16
// code units, to text.
func applyTextEdits(t *testing.T, text string, edits []protocol.TextEdit) string {
	t.Helper()
	offset := func(position protocol.Position) int {
		lineStart := 0
		for range position.Line {
			index := strings.IndexByte(text[lineStart:], '\n')
			require.NotEqual(t, -1, index, "line %d is past the end of the text", position.Line)
			lineStart += index + 1
		}
		character := int(position.Character)
		units := 0
		for i, r := range text[lineStart:] {
			if units == character {
				return lineStart + i
			}
			require.NotEqual(t, '\n', r, "character %d is past the end of line %d", position.Character, position.Line)
			units += utf16.RuneLen(r)
		}
		require.Equal(t, character, units, "character %d is past the end of the text", position.Character)
		return len(text)
	}
	var builder strings.Builder
	previousEnd := 0
	for _, edit := range edits {
		start, end := offset(edit.Range.Start), offset(edit.Range.End)
		require.GreaterOrEqual(t, start, previousEnd, "edits overlap or are out of order")
		builder.WriteString(text[previousEnd:start])
		builder.WriteString(edit.NewText)
		previousEnd = end
	}
	builder.WriteString(text[previousEnd:])
	return builder.String()
}
