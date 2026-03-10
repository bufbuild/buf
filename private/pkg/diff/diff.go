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

// Package diff implements diffing.
package diff

import (
	"bytes"
	"fmt"
	"path/filepath"

	"znkr.io/diff/textdiff"
)

// Diff returns a unified diff of b1 and b2, labeled with filename1 and
// filename2.
//
// Returns nil if b1 and b2 are equal.
func Diff(
	b1 []byte,
	b2 []byte,
	filename1 string,
	filename2 string,
	options ...DiffOption,
) []byte {
	diffOptions := newDiffOptions()
	for _, option := range options {
		option(diffOptions)
	}
	if bytes.Equal(b1, b2) {
		return nil
	}
	// Always print filepath with slash separator.
	filename1 = filepath.ToSlash(filename1)
	filename2 = filepath.ToSlash(filename2)
	if filename1 == filename2 {
		filename1 = filename1 + ".orig"
	}
	var buffer bytes.Buffer
	if !diffOptions.suppressCommands {
		fmt.Fprintf(&buffer, "diff -u %s %s\n", filename1, filename2)
	}
	fmt.Fprintf(&buffer, "--- %s\n+++ %s\n", filename1, filename2)
	buffer.Write(textdiff.Unified(b1, b2))
	return buffer.Bytes()
}

// DiffOption is an option for Diff.
type DiffOption func(*diffOptions)

// DiffWithSuppressCommands returns a new DiffOption that suppresses printing of commands.
func DiffWithSuppressCommands() DiffOption {
	return func(diffOptions *diffOptions) {
		diffOptions.suppressCommands = true
	}
}

type diffOptions struct {
	suppressCommands bool
}

func newDiffOptions() *diffOptions {
	return &diffOptions{}
}
