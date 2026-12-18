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

package diff_test

import (
	"testing"

	"github.com/bufbuild/buf/private/pkg/diff"
	"github.com/stretchr/testify/assert"
)

func TestDiff(t *testing.T) {
	t.Parallel()
	t.Run("equal", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, diff.Diff([]byte("a\n"), []byte("a\n"), "a.proto", "a.proto"))
	})
	t.Run("same-filename", func(t *testing.T) {
		t.Parallel()
		assert.Equal(
			t,
			`diff -u a.proto.orig a.proto
--- a.proto.orig
+++ a.proto
@@ -1,3 +1,3 @@
 a
-b
+c
 d
`,
			string(diff.Diff([]byte("a\nb\nd\n"), []byte("a\nc\nd\n"), "a.proto", "a.proto")),
		)
	})
	t.Run("suppress-commands-no-trailing-newline", func(t *testing.T) {
		t.Parallel()
		assert.Equal(
			t,
			`--- one/a.proto
+++ two/a.proto
@@ -1 +1 @@
-a
\ No newline at end of file
+a
`,
			string(diff.Diff([]byte("a"), []byte("a\n"), "one/a.proto", "two/a.proto", diff.DiffWithSuppressCommands())),
		)
	})
	t.Run("filename-with-space", func(t *testing.T) {
		t.Parallel()
		assert.Equal(
			t,
			"--- my file.proto.orig\t\n+++ my file.proto\t\n@@ -1 +1 @@\n-a\n+b\n",
			string(diff.Diff([]byte("a\n"), []byte("b\n"), "my file.proto", "my file.proto", diff.DiffWithSuppressCommands())),
		)
	})
}
