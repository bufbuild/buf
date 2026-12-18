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
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func TestDocumentHighlight(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	testProtoPath, err := filepath.Abs("testdata/document_highlight/highlight.proto")
	require.NoError(t, err)

	typesProtoPath, err := filepath.Abs("testdata/document_highlight/types.proto")
	require.NoError(t, err)

	clientJSONConn, testURI := setupLSPServer(t, testProtoPath)
	typesURI := uri.File(typesProtoPath)

	type highlightLocation struct {
		line           uint32
		startCharacter uint32
		endCharacter   uint32
		kind           protocol.DocumentHighlightKind
	}
	tests := []struct {
		name               string
		targetURI          uri.URI
		line               uint32
		character          uint32
		expectedHighlights []highlightLocation
	}{
		{
			name:      "highlight_product_message",
			targetURI: testURI,
			line:      7,
			character: 8,
			expectedHighlights: []highlightLocation{
				{line: 7, startCharacter: 8, endCharacter: 15, kind: protocol.DocumentHighlightKindWrite},   // message Product (definition)
				{line: 11, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product related
				{line: 16, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in Catalog
				{line: 33, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in GetProductResponse
				{line: 41, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in ListProductsResponse
				{line: 49, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in StreamProductsResponse
				{line: 53, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in UploadProductsRequest
				{line: 65, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in DownloadProductsResponse
				{line: 117, startCharacter: 14, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Product in map<string, Product>
			},
		},
		{
			name:      "highlight_from_reference",
			targetURI: testURI,
			line:      11,
			character: 11,
			expectedHighlights: []highlightLocation{
				{line: 7, startCharacter: 8, endCharacter: 15, kind: protocol.DocumentHighlightKindWrite},   // message Product (definition)
				{line: 11, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product related
				{line: 16, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in Catalog
				{line: 33, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in GetProductResponse
				{line: 41, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in ListProductsResponse
				{line: 49, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in StreamProductsResponse
				{line: 53, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in UploadProductsRequest
				{line: 65, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in DownloadProductsResponse
				{line: 117, startCharacter: 14, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Product in map<string, Product>
			},
		},
		{
			name:      "highlight_catalog_message",
			targetURI: testURI,
			line:      14,
			character: 8,
			expectedHighlights: []highlightLocation{
				{line: 14, startCharacter: 8, endCharacter: 15, kind: protocol.DocumentHighlightKindWrite}, // message Catalog (definition)
			},
		},
		{
			name:      "highlight_category_enum_from_types",
			targetURI: typesURI,
			line:      4,
			character: 5,
			expectedHighlights: []highlightLocation{
				{line: 4, startCharacter: 5, endCharacter: 13, kind: protocol.DocumentHighlightKindWrite}, // enum Category (definition)
			},
		},
		{
			name:      "highlight_enum_value",
			targetURI: typesURI,
			line:      6,
			character: 2,
			expectedHighlights: []highlightLocation{
				{line: 6, startCharacter: 2, endCharacter: 22, kind: protocol.DocumentHighlightKindWrite},
			},
		},
		{
			name:               "no_highlight_on_service",
			targetURI:          testURI,
			line:               20,
			character:          8,
			expectedHighlights: nil, // Services should not be highlighted
		},
		{
			name:               "no_highlight_on_rpc_method",
			targetURI:          testURI,
			line:               21,
			character:          6,
			expectedHighlights: nil, // RPC methods should not be highlighted
		},
		{
			name:      "highlight_request_message",
			targetURI: testURI,
			line:      28,
			character: 8,
			expectedHighlights: []highlightLocation{
				{line: 28, startCharacter: 8, endCharacter: 25, kind: protocol.DocumentHighlightKindWrite}, // message GetProductRequest (definition)
				{line: 21, startCharacter: 17, endCharacter: 34, kind: protocol.DocumentHighlightKindRead}, // GetProductRequest in rpc
			},
		},
		{
			name:               "no_highlight_on_field_name",
			targetURI:          testURI,
			line:               8,
			character:          9,
			expectedHighlights: nil, // Field names should not be highlighted
		},
		{
			name:      "highlight_nested_message",
			targetURI: testURI,
			line:      69,
			character: 10,
			expectedHighlights: []highlightLocation{
				{line: 69, startCharacter: 10, endCharacter: 14, kind: protocol.DocumentHighlightKindWrite}, // message Item (definition)
				{line: 73, startCharacter: 11, endCharacter: 15, kind: protocol.DocumentHighlightKindRead},  // repeated Item items (reference)
			},
		},
		{
			name:      "highlight_nested_enum",
			targetURI: testURI,
			line:      74,
			character: 7,
			expectedHighlights: []highlightLocation{
				{line: 74, startCharacter: 7, endCharacter: 13, kind: protocol.DocumentHighlightKindWrite}, // enum Status (definition)
				{line: 79, startCharacter: 2, endCharacter: 8, kind: protocol.DocumentHighlightKindRead},   // Status status (reference)
			},
		},
		{
			name:      "highlight_nested_enum_value",
			targetURI: testURI,
			line:      76,
			character: 4,
			expectedHighlights: []highlightLocation{
				{line: 76, startCharacter: 4, endCharacter: 18, kind: protocol.DocumentHighlightKindWrite},
			},
		},
		{
			name:               "no_highlight_on_oneof_field",
			targetURI:          testURI,
			line:               81,
			character:          11,
			expectedHighlights: nil, // Oneof field names should not be highlighted
		},
		{
			name:               "no_highlight_on_keyword",
			targetURI:          testURI,
			line:               7,
			character:          0,
			expectedHighlights: nil,
		},
		{
			name:               "no_highlight_on_primitive_type",
			targetURI:          testURI,
			line:               8,
			character:          2,
			expectedHighlights: nil,
		},
		{
			name:               "no_highlight_on_field_number",
			targetURI:          testURI,
			line:               8,
			character:          14,
			expectedHighlights: nil,
		},
		{
			name:      "highlight_fully_qualified_reference",
			targetURI: testURI,
			line:      105, // Line 106 in file (1-indexed) = line 105 (0-indexed)
			character: 8,
			expectedHighlights: []highlightLocation{
				{line: 105, startCharacter: 8, endCharacter: 16, kind: protocol.DocumentHighlightKindWrite}, // message Metadata (definition)
				{line: 111, startCharacter: 2, endCharacter: 10, kind: protocol.DocumentHighlightKindRead},  // Metadata short_reference
				{line: 112, startCharacter: 2, endCharacter: 23, kind: protocol.DocumentHighlightKindRead},  // highlight.v1.Metadata qualified_reference (entire span)
				{line: 118, startCharacter: 13, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Metadata in map<int32, Metadata>
			},
		},
		{
			name:      "highlight_from_short_reference",
			targetURI: testURI,
			line:      111, // Line 112 in file (1-indexed) = line 111 (0-indexed)
			character: 2,
			expectedHighlights: []highlightLocation{
				{line: 105, startCharacter: 8, endCharacter: 16, kind: protocol.DocumentHighlightKindWrite}, // message Metadata (definition)
				{line: 111, startCharacter: 2, endCharacter: 10, kind: protocol.DocumentHighlightKindRead},  // Metadata short_reference
				{line: 112, startCharacter: 2, endCharacter: 23, kind: protocol.DocumentHighlightKindRead},  // highlight.v1.Metadata qualified_reference (entire span)
				{line: 118, startCharacter: 13, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Metadata in map<int32, Metadata>
			},
		},
		{
			name:      "highlight_from_qualified_reference",
			targetURI: testURI,
			line:      112, // Line 113 in file (1-indexed) = line 112 (0-indexed)
			character: 20,
			expectedHighlights: []highlightLocation{
				{line: 105, startCharacter: 8, endCharacter: 16, kind: protocol.DocumentHighlightKindWrite}, // message Metadata (definition)
				{line: 111, startCharacter: 2, endCharacter: 10, kind: protocol.DocumentHighlightKindRead},  // Metadata short_reference
				{line: 112, startCharacter: 2, endCharacter: 23, kind: protocol.DocumentHighlightKindRead},  // highlight.v1.Metadata qualified_reference (entire span)
				{line: 118, startCharacter: 13, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Metadata in map<int32, Metadata>
			},
		},
		{
			name:      "highlight_streaming_rpc_input_excludes_stream_keyword",
			targetURI: testURI,
			line:      23, // Line 24: rpc StreamProducts(stream StreamProductsRequest)
			character: 30,
			expectedHighlights: []highlightLocation{
				{line: 44, startCharacter: 8, endCharacter: 29, kind: protocol.DocumentHighlightKindWrite}, // message StreamProductsRequest (definition)
				{line: 23, startCharacter: 28, endCharacter: 49, kind: protocol.DocumentHighlightKindRead}, // StreamProductsRequest in RPC input (excluding "stream ")
			},
		},
		{
			name:      "highlight_streaming_rpc_output_excludes_stream_keyword",
			targetURI: testURI,
			line:      23, // Line 24: returns (stream StreamProductsResponse)
			character: 70,
			expectedHighlights: []highlightLocation{
				{line: 48, startCharacter: 8, endCharacter: 30, kind: protocol.DocumentHighlightKindWrite}, // message StreamProductsResponse (definition)
				{line: 23, startCharacter: 67, endCharacter: 89, kind: protocol.DocumentHighlightKindRead}, // StreamProductsResponse in RPC output (excluding "stream ")
			},
		},
		{
			name:      "highlight_from_streaming_request_definition",
			targetURI: testURI,
			line:      44, // message StreamProductsRequest
			character: 8,
			expectedHighlights: []highlightLocation{
				{line: 44, startCharacter: 8, endCharacter: 29, kind: protocol.DocumentHighlightKindWrite}, // message StreamProductsRequest (definition)
				{line: 23, startCharacter: 28, endCharacter: 49, kind: protocol.DocumentHighlightKindRead}, // StreamProductsRequest in RPC (excluding "stream ")
			},
		},
		{
			name:      "highlight_client_streaming_rpc_input",
			targetURI: testURI,
			line:      24, // Line 25: rpc UploadProducts(stream UploadProductsRequest)
			character: 30,
			expectedHighlights: []highlightLocation{
				{line: 52, startCharacter: 8, endCharacter: 29, kind: protocol.DocumentHighlightKindWrite}, // message UploadProductsRequest (definition)
				{line: 24, startCharacter: 28, endCharacter: 49, kind: protocol.DocumentHighlightKindRead}, // UploadProductsRequest in RPC (excluding "stream ")
			},
		},
		{
			name:      "highlight_server_streaming_rpc_output",
			targetURI: testURI,
			line:      25, // Line 26: returns (stream DownloadProductsResponse)
			character: 70,
			expectedHighlights: []highlightLocation{
				{line: 64, startCharacter: 8, endCharacter: 32, kind: protocol.DocumentHighlightKindWrite}, // message DownloadProductsResponse (definition)
				{line: 25, startCharacter: 64, endCharacter: 88, kind: protocol.DocumentHighlightKindRead}, // DownloadProductsResponse in RPC (excluding "stream ")
			},
		},
		{
			name:               "highlight_map_keyword_no_highlights",
			targetURI:          testURI,
			line:               116, // Line 117: map<string, int32> attributes = 1;
			character:          2,   // Clicking on "map" keyword
			expectedHighlights: nil, // "map" is a static symbol, should not highlight
		},
		{
			name:               "highlight_map_builtin_type_no_highlights",
			targetURI:          testURI,
			line:               116, // Line 117: map<string, int32> attributes = 1;
			character:          5,   // Clicking on "string" builtin type
			expectedHighlights: nil, // Builtin types should not highlight references
		},
		{
			name:               "highlight_map_field_name_no_highlights",
			targetURI:          testURI,
			line:               116, // Line 117: map<string, int32> attributes = 1;
			character:          24,  // Clicking on "attributes" field name
			expectedHighlights: nil, // Map field names should not highlight
		},
		{
			name:      "highlight_map_custom_type_product",
			targetURI: testURI,
			line:      117, // Line 118: map<string, Product> product_map = 2;
			character: 17,  // Clicking on "Product" in map value type
			expectedHighlights: []highlightLocation{
				{line: 7, startCharacter: 8, endCharacter: 15, kind: protocol.DocumentHighlightKindWrite},   // message Product (definition)
				{line: 11, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product related
				{line: 16, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in Catalog
				{line: 33, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in GetProductResponse
				{line: 41, startCharacter: 11, endCharacter: 18, kind: protocol.DocumentHighlightKindRead},  // repeated Product products in ListProductsResponse
				{line: 49, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in StreamProductsResponse
				{line: 53, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in UploadProductsRequest
				{line: 65, startCharacter: 2, endCharacter: 9, kind: protocol.DocumentHighlightKindRead},    // Product product in DownloadProductsResponse
				{line: 117, startCharacter: 14, endCharacter: 21, kind: protocol.DocumentHighlightKindRead}, // Product in map<string, Product>
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var highlights []protocol.DocumentHighlight
			_, highlightErr := clientJSONConn.Call(ctx, protocol.MethodTextDocumentDocumentHighlight, protocol.DocumentHighlightParams{
				TextDocumentPositionParams: protocol.TextDocumentPositionParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: tt.targetURI,
					},
					Position: protocol.Position{
						Line:      tt.line,
						Character: tt.character,
					},
				},
			}, &highlights)
			require.NoError(t, highlightErr)

			if tt.expectedHighlights == nil {
				require.Empty(t, highlights)
			} else {
				require.Len(t, highlights, len(tt.expectedHighlights))

				for _, expectedHighlight := range tt.expectedHighlights {
					idx := slices.IndexFunc(highlights, func(h protocol.DocumentHighlight) bool {
						return h.Range.Start.Line == expectedHighlight.line &&
							h.Range.Start.Character == expectedHighlight.startCharacter &&
							h.Range.End.Character == expectedHighlight.endCharacter &&
							h.Kind == expectedHighlight.kind
					})
					assert.NotEqual(t, -1, idx, "expected highlight at line %d:%d-%d with kind %v not found", expectedHighlight.line, expectedHighlight.startCharacter, expectedHighlight.endCharacter, expectedHighlight.kind)
				}
			}
		})
	}
}
