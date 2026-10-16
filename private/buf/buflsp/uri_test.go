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
	"path/filepath"
	"testing"

	"github.com/bufbuild/buf/private/pkg/osext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// TestURIParse verifies that URIs parse to the encoding of VS Code's microsoft/vscode-uri.
// The server looks up files by the URIs clients send, which must match the URIs that
// [FilePathToURI] builds.
func TestURIParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    uri.URI
		expected uri.URI
	}{
		{
			name:     "unix-path-unchanged",
			input:    "file:///home/user/project/foo.proto",
			expected: "file:///home/user/project/foo.proto",
		},
		{
			name:     "at-sign-encoded",
			input:    "file:///home/user@host/project/foo.proto",
			expected: "file:///home/user%40host/project/foo.proto",
		},
		{
			name:     "windows-drive-letter-uppercased-and-colon-encoded",
			input:    "file:///C:/Users/project/foo.proto",
			expected: "file:///c%3A/Users/project/foo.proto",
		},
		{
			name:     "windows-lowercase-drive-letter-colon-encoded",
			input:    "file:///d:/Users/project/foo.proto",
			expected: "file:///d%3A/Users/project/foo.proto",
		},
		{
			name:     "non-file-uri-colon-not-encoded",
			input:    "untitled:Untitled-1",
			expected: "untitled:Untitled-1",
		},
		{
			name:     "non-file-uri-at-sign-encoded",
			input:    "untitled:user@host",
			expected: "untitled:user%40host",
		},
		{
			name:     "at-sign-and-windows-drive-letter-both-encoded",
			input:    "file:///C:/Users/user@host/foo.proto",
			expected: "file:///c%3A/Users/user%40host/foo.proto",
		},
		{
			name:     "space-in-path-encoded-as-percent-20",
			input:    "file:///Users/bufbot/My Documents/foo.proto",
			expected: "file:///Users/bufbot/My%20Documents/foo.proto",
		},
		{
			name:     "already-encoded-space-is-idempotent",
			input:    "file:///Users/bufbot/My%20Documents/foo.proto",
			expected: "file:///Users/bufbot/My%20Documents/foo.proto",
		},
		{
			name:     "already-encoded-at-sign-is-idempotent",
			input:    "file:///home/user%40host/project/foo.proto",
			expected: "file:///home/user%40host/project/foo.proto",
		},
		{
			name:     "already-encoded-windows-drive-letter-lowercased",
			input:    "file:///C%3A/Users/project/foo.proto",
			expected: "file:///c%3A/Users/project/foo.proto",
		},
		{
			name:     "percent-literal-in-filename-not-double-encoded",
			input:    "file:///path/100%25done/foo.proto",
			expected: "file:///path/100%25done/foo.proto",
		},
		{
			name:     "space-at-sign-and-windows-drive-letter",
			input:    "file:///C:/Users/user@host/My Documents/foo.proto",
			expected: "file:///c%3A/Users/user%40host/My%20Documents/foo.proto",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			parsed, err := uri.Parse(string(test.input))
			require.NoError(t, err)
			assert.Equal(t, test.expected, parsed)
			data, err := protocol.Marshal(string(test.input))
			require.NoError(t, err)
			var identifier protocol.TextDocumentIdentifier
			require.NoError(t, lspCodec{}.Unmarshal([]byte(`{"uri":`+string(data)+`}`), &identifier))
			assert.Equal(t, test.expected, identifier.URI)
		})
	}
}

func TestFilePathToURIRelative(t *testing.T) {
	t.Parallel()

	workingDirPath, err := osext.Getwd()
	require.NoError(t, err)
	assert.Equal(t, FilePathToURI(filepath.Join(workingDirPath, "foo.proto")), FilePathToURI("foo.proto"))
}
