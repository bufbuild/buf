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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
)

// TestCELSignatureHelp asks for signature help at the | in each expression of
// testdata/hover/cel_signature_help.proto.
func TestCELSignatureHelp(t *testing.T) {
	t.Parallel()

	testProtoPath, err := filepath.Abs("testdata/hover/cel_signature_help.proto")
	require.NoError(t, err)
	content, err := os.ReadFile(testProtoPath)
	require.NoError(t, err)
	lines := strings.Split(string(content), "\n")
	clientJSONConn, testURI := setupLSPServer(t, testProtoPath)

	testCases := []struct {
		name       string
		src        string // an expression in the file, with | at the cursor
		wantLabel  string // in some signature's label; empty for no signature help
		wantArg    uint32
		wantActive string // if set, the active signature's label
	}{
		{name: "global", src: "size(|this) > 0", wantLabel: "size(", wantActive: "size(string) -> int"},
		{name: "global_map", src: "size(|this) > 2", wantLabel: "size(", wantActive: "size(map(<A>, <B>)) -> int"},
		{name: "predefined_rule", src: "size(|rule) > 0", wantLabel: "size(", wantActive: "size(list(<A>)) -> int"},
		{name: "member", src: "this.size(|) > 1", wantLabel: ".size(", wantActive: "string.size() -> int"},
		{name: "first_arg", src: "this.substring(|1, 3) != ''", wantLabel: ".substring(", wantArg: 0},
		{name: "second_arg", src: "this.substring(1, |3) != ''", wantLabel: ".substring(", wantArg: 1},
		{name: "nested", src: "size(string(|42)) > 0", wantLabel: "string("},
		{name: "protovalidate_function", src: "this.isEmail(|)", wantLabel: ".isEmail("},
		{name: "unclosed", src: "size(| ", wantLabel: "size("},
		{name: "unclosed_after_comma", src: "matches(this, |", wantLabel: "matches(", wantArg: 1},
		{name: "at_open_paren", src: "size|(this) > 0"},
		{name: "not_a_call", src: "this != |''"},
		{name: "grouping_only", src: "(1 + |2) > 0"},
		{name: "unknown_function", src: "unknown_fn(|this) != ''"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			before, after, _ := strings.Cut(tc.src, "|")
			quoted := `"` + before + after + `"`
			var position protocol.Position
			found := false
			for i, line := range lines {
				if col := strings.Index(line, quoted); col >= 0 {
					position = protocol.Position{Line: uint32(i), Character: uint32(col + 1 + len(before))}
					found = true
					break
				}
			}
			require.True(t, found, "no expression %s in the file", quoted)

			var result *protocol.SignatureHelp
			_, err := clientJSONConn.Call(t.Context(), protocol.MethodTextDocumentSignatureHelp, protocol.SignatureHelpParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: testURI},
					Position:     position,
				},
			}, &result)
			require.NoError(t, err)

			if tc.wantLabel == "" {
				assert.Nil(t, result)
				return
			}
			require.NotNil(t, result)
			var labels []string
			for _, signature := range result.Signatures {
				labels = append(labels, signature.Label)
				// Each parameter is a whole type in the label, never a piece of the
				// signature around it.
				for _, param := range signature.Parameters {
					offsets, ok := param.Label.(protocol.ParameterInformationLabelTuple)
					require.True(t, ok)
					typeName := signature.Label[offsets[0]:offsets[1]]
					assert.Equal(t, strings.Count(typeName, "("), strings.Count(typeName, ")"), typeName)
					assert.Equal(t, strings.TrimSpace(typeName), typeName)
					assert.NotContains(t, typeName, "->")
				}
			}
			assert.True(t, slices.ContainsFunc(labels, func(label string) bool { return strings.Contains(label, tc.wantLabel) }), "no signature in %v contains %q", labels, tc.wantLabel)
			arg, _ := result.ActiveParameter.Get()
			assert.Equal(t, tc.wantArg, arg)
			if tc.wantActive != "" {
				require.NotNil(t, result.ActiveSignature)
				assert.Equal(t, tc.wantActive, labels[*result.ActiveSignature])
			}
		})
	}
}
