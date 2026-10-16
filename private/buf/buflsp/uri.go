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

	"go.lsp.dev/uri"
)

// FilePathToURI converts a file path to a file URI, encoded as VS Code's microsoft/vscode-uri
// encodes it so that it matches the URIs clients send.
//
// Relative paths are resolved against the current working directory.
func FilePathToURI(path string) uri.URI {
	if absolutePath, err := filepath.Abs(path); err == nil {
		path = absolutePath
	}
	return uri.File(path)
}

func fileURIBase(fileURI uri.URI) string {
	if !fileURI.IsFile() {
		return ""
	}
	return filepath.Base(fileURI.FsPath())
}
