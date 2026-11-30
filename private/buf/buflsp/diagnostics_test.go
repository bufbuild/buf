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
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"buf.build/go/app"
	"buf.build/go/app/appext"
	"github.com/bufbuild/buf/private/buf/bufctl"
	"github.com/bufbuild/buf/private/buf/buflsp"
	"github.com/bufbuild/buf/private/buf/bufwkt/bufwktstore"
	"github.com/bufbuild/buf/private/bufpkg/bufmodule"
	"github.com/bufbuild/buf/private/bufpkg/bufplugin"
	"github.com/bufbuild/buf/private/bufpkg/bufpolicy"
	"github.com/bufbuild/buf/private/pkg/git"
	"github.com/bufbuild/buf/private/pkg/httpauth"
	"github.com/bufbuild/buf/private/pkg/slogtestext"
	"github.com/bufbuild/buf/private/pkg/storage/storageos"
	"github.com/bufbuild/buf/private/pkg/wasm"
	"github.com/bufbuild/protocompile/experimental/incremental"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// setupLSPServerWithDiagnostics creates and initializes an LSP server for testing with diagnostic capture.
func setupLSPServerWithDiagnostics(
	t *testing.T,
	testProtoPath string,
) (jsonrpc2.Conn, uri.URI, *diagnosticsCapture) {
	t.Helper()
	return setupLSPServerWithDiagnosticsForRoot(t, filepath.Dir(testProtoPath), testProtoPath)
}

// setupLSPServerWithDiagnosticsForRoot is like setupLSPServerWithDiagnostics, but
// initializes the server with the given root directory and serve options.
func setupLSPServerWithDiagnosticsForRoot(
	t *testing.T,
	rootDirPath string,
	testProtoPath string,
	options ...buflsp.ServeOption,
) (jsonrpc2.Conn, uri.URI, *diagnosticsCapture) {
	t.Helper()

	ctx := t.Context()

	logger := slogtestext.NewLogger(t, slogtestext.WithLogLevel(appext.LogLevelInfo))

	appContainer, err := app.NewContainerForOS()
	require.NoError(t, err)

	nameContainer, err := appext.NewNameContainer(appContainer, "buf-test")
	require.NoError(t, err)
	appextContainer := appext.NewContainer(nameContainer, logger, appext.LogLevelInfo, appext.LogFormatText)

	graphProvider := bufmodule.NopGraphProvider
	moduleDataProvider := bufmodule.NopModuleDataProvider
	commitProvider := bufmodule.NopCommitProvider
	pluginKeyProvider := bufplugin.NopPluginKeyProvider
	pluginDataProvider := bufplugin.NopPluginDataProvider
	policyKeyProvider := bufpolicy.NopPolicyKeyProvider
	policyDataProvider := bufpolicy.NopPolicyDataProvider

	tmpDir := t.TempDir()
	storageBucket, err := storageos.NewProvider().NewReadWriteBucket(tmpDir)
	require.NoError(t, err)

	wktStore := bufwktstore.NewStore(logger, storageBucket)

	controller, err := bufctl.NewController(
		logger,
		appContainer,
		graphProvider,
		nopModuleKeyProvider{},
		moduleDataProvider,
		commitProvider,
		pluginKeyProvider,
		pluginDataProvider,
		policyKeyProvider,
		policyDataProvider,
		wktStore,
		&http.Client{},
		httpauth.NewNopAuthenticator(),
		git.ClonerOptions{},
	)
	require.NoError(t, err)

	wktBucket, err := wktStore.GetBucket(ctx)
	require.NoError(t, err)

	wasmRuntime, err := wasm.NewRuntime(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, wasmRuntime.Close(ctx))
	})

	queryExecutor := incremental.New()

	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() {
		require.NoError(t, serverConn.Close())
		require.NoError(t, clientConn.Close())
	})

	stream := jsonrpc2.NewStream(serverConn)

	conn, err := buflsp.Serve(
		ctx,
		"test",
		wktBucket,
		appextContainer,
		controller,
		wasmRuntime,
		stream,
		queryExecutor,
		nopModuleKeyProvider{},
		bufmodule.NopGraphProvider,
		nopCuratedPluginVersionProvider{},
		options...,
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, conn.Close())
	})

	capture := newDiagnosticsCapture()

	clientJSONConn := newClientConn(ctx, capture, clientConn)
	t.Cleanup(func() {
		require.NoError(t, clientJSONConn.Close())
	})

	testURI := buflsp.FilePathToURI(testProtoPath)
	var initResult protocol.InitializeResult
	_, initErr := clientJSONConn.Call(ctx, protocol.MethodInitialize, &protocol.InitializeParams{
		RootURI: new(uri.File(rootDirPath)),
		Capabilities: protocol.ClientCapabilities{
			TextDocument: &protocol.TextDocumentClientCapabilities{},
		},
	}, &initResult)
	require.NoError(t, initErr)

	err = clientJSONConn.Notify(ctx, protocol.MethodInitialized, &protocol.InitializedParams{})
	require.NoError(t, err)

	testProtoContent, err := os.ReadFile(testProtoPath)
	require.NoError(t, err)

	err = clientJSONConn.Notify(ctx, protocol.MethodTextDocumentDidOpen, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:        testURI,
			LanguageID: "protobuf",
			Version:    1,
			Text:       string(testProtoContent),
		},
	})
	require.NoError(t, err)

	return clientJSONConn, testURI, capture
}

// TestDiagnostics tests various diagnostic scenarios published by the LSP server.
func TestDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		protoFile           string
		expectedDiagnostics []protocol.Diagnostic
	}{
		{
			name:                "valid_proto_no_diagnostics",
			protoFile:           "testdata/diagnostics/valid.proto",
			expectedDiagnostics: []protocol.Diagnostic{},
		},
		{
			name:      "syntax_error_diagnostic",
			protoFile: "testdata/diagnostics/syntax_error.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 8, Character: 0},
						End:   protocol.Position{Line: 8, Character: 1},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("unexpected `}` after definition"),
				},
			},
		},
		{
			name:      "unused_import_diagnostic_with_tag",
			protoFile: "testdata/diagnostics/unused_import.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 4, Character: 0},
						End:   protocol.Position{Line: 4, Character: 41},
					},
					Severity: protocol.DiagnosticSeverityWarning,
					Code:     protocol.String("IMPORT_USED"),
					CodeDescription: protocol.CodeDescription{
						Href: "https://buf.build/docs/lint/rules/#import_used",
					},
					Source:  protocol.NewOptional("buf lint"),
					Message: protocol.String(`Import "google/protobuf/timestamp.proto" is unused.`),
					Tags:    protocol.NewDiagnosticTags(protocol.DiagnosticTagUnnecessary),
				},
			},
		},
		{
			name:      "unresolved_import_diagnostic",
			protoFile: "testdata/diagnostics/unresolved_import.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 5, Character: 0},
						End:   protocol.Position{Line: 5, Character: 30},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("imported file does not exist"),
				},
			},
		},
		{
			name:      "invalid_map_key_type_with_help",
			protoFile: "testdata/diagnostics/invalid_map_key.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 6, Character: 6},
						End:   protocol.Position{Line: 6, Character: 12},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("expected map key type, found scalar type `double`\nhelp: valid map key types are integer types, `string`, and `bool`"),
				},
			},
		},
		{
			name:      "enum_map_key_type_with_multiple_helps",
			protoFile: "testdata/diagnostics/enum_map_key.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 10, Character: 6},
						End:   protocol.Position{Line: 10, Character: 12},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("expected map key type, found enum type `diagnostics.v1.Status`\nhelp: valid map key types are integer types, `string`, and `bool`\nhelp: counterintuitively, user-defined enum types cannot be used as keys"),
				},
			},
		},
		{
			name:      "unknown_type_with_scope_help",
			protoFile: "testdata/diagnostics/unknown_type.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 6, Character: 2},
						End:   protocol.Position{Line: 6, Character: 13},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("cannot find `UnknownType` in this scope\nhelp: the full name of this scope is `diagnostics.v1.TestMessage`"),
				},
			},
		},
		{
			// group syntax is only valid in proto2; using it in proto3 produces
			// an error with a note pointing to the correct syntax version.
			name:      "group_syntax_in_proto3_with_note",
			protoFile: "testdata/diagnostics/group_proto3.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 6, Character: 2},
						End:   protocol.Position{Line: 6, Character: 7},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("group syntax is not supported\nnote: group syntax is only available in proto2"),
				},
			},
		},
		{
			// map-typed extensions are not supported; the error includes a help
			// message suggesting a workaround.
			name:      "map_typed_extension_with_help",
			protoFile: "testdata/diagnostics/map_typed_extension.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 10, Character: 2},
						End:   protocol.Position{Line: 10, Character: 21},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("unsupported map-typed extension\nhelp: extensions cannot be map-typed; instead, define a message type with a map-typed field"),
				},
			},
		},
		{
			// placing package before syntax triggers an error with a note explaining
			// that syntax must be the first declaration. Without a valid syntax
			// declaration, the parser falls back to proto2 mode and also produces a
			// secondary error for proto3-style unqualified field declarations.
			name:      "syntax_not_first_with_note",
			protoFile: "testdata/diagnostics/syntax_not_first.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 2, Character: 0},
						End:   protocol.Position{Line: 2, Character: 18},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("unexpected `syntax` declaration\nnote: a `syntax` declaration must be the first declaration in a file"),
				},
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 5, Character: 2},
						End:   protocol.Position{Line: 5, Character: 8},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("unexpected type name\nnote: modifiers are required in proto2"),
				},
			},
		},
		{
			// using a synthetic map entry type as a field type is not permitted;
			// the error includes a help message explaining why.
			name:      "map_entry_type_misuse_with_help",
			protoFile: "testdata/diagnostics/map_entry_type_misuse.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 7, Character: 2},
						End:   protocol.Position{Line: 7, Character: 13},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("use of synthetic map entry type\nhelp: despite having a user-visible symbol, map entry types cannot be used as field types"),
				},
			},
		},
		{
			// compact_option_colon uses ':' instead of '=' inside [...] options,
			// which triggers a note explaining the correct syntax.
			name:      "compact_option_colon_with_note",
			protoFile: "testdata/diagnostics/compact_option_colon.proto",
			expectedDiagnostics: []protocol.Diagnostic{
				{
					Range: protocol.Range{
						Start: protocol.Position{Line: 7, Character: 29},
						End:   protocol.Position{Line: 7, Character: 30},
					},
					Severity: protocol.DiagnosticSeverityError,
					Source:   protocol.NewOptional("buf-lsp"),
					Message:  protocol.String("unexpected `:` in compact option\nnote: top-level `option` assignment uses `=`, not `:`"),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				protoPath, err := filepath.Abs(tt.protoFile)
				require.NoError(t, err)

				_, testURI, capture := setupLSPServerWithDiagnostics(t, protoPath)

				// Wait for diagnostics to be published
				diagnostics := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
					return len(p.Diagnostics) >= len(tt.expectedDiagnostics)
				})

				require.NotNil(t, diagnostics, "expected diagnostics to be published")
				assert.Equal(t, testURI, diagnostics.URI)

				// Check that we have the expected number of diagnostics
				require.Len(t, diagnostics.Diagnostics, len(tt.expectedDiagnostics),
					"expected %d diagnostic(s), got %d", len(tt.expectedDiagnostics), len(diagnostics.Diagnostics))

				// Compare each diagnostic directly
				for i, expected := range tt.expectedDiagnostics {
					actual := diagnostics.Diagnostics[i]
					assert.Equal(t, expected, actual, "diagnostic %d mismatch", i)
				}
			})
		})
	}
}

// TestDiagnosticsConfigOverride verifies that a config override is used in place
// of discovering a buf.yaml, with module paths relative to the client's root.
func TestDiagnosticsConfigOverride(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		rootDirPath, err := filepath.Abs("testdata/config_override")
		require.NoError(t, err)
		protoPath := filepath.Join(rootDirPath, "proto", "foo", "v1", "foo.proto")
		configPath := filepath.Join(rootDirPath, "config", "buf.yaml")

		_, testURI, capture := setupLSPServerWithDiagnosticsForRoot(
			t,
			rootDirPath,
			protoPath,
			buflsp.WithConfigOverride(configPath),
		)

		// Wait for the publish from the asynchronous checks.
		diagnostics := capture.waitForPublishCount(t, testURI, 2)
		require.NotNil(t, diagnostics)
		// The import resolves via the override's module path, and only the
		// override's lint rules apply.
		require.Len(t, diagnostics.Diagnostics, 1, "got %+v", diagnostics.Diagnostics)
		assert.Equal(t, protocol.String("FIELD_LOWER_SNAKE_CASE"), diagnostics.Diagnostics[0].Code)
	})
}

// TestDiagnosticsUpdate tests that diagnostics are updated when file content changes.
func TestDiagnosticsUpdate(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		protoPath, err := filepath.Abs("testdata/diagnostics/valid.proto")
		require.NoError(t, err)

		clientJSONConn, testURI, capture := setupLSPServerWithDiagnostics(t, protoPath)

		ctx := t.Context()

		// Wait for initial diagnostics (should be empty for valid file)
		initialDiagnostics := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			return true // Accept any diagnostics
		})
		require.NotNil(t, initialDiagnostics)
		assert.Empty(t, initialDiagnostics.Diagnostics, "expected no initial diagnostics for valid file")

		// Update the file with invalid content (missing semicolon)
		invalidContent := `syntax = "proto3";

package diagnostics.v1;

message TestMessage {
  string name = 1
  // Missing semicolon above
}
`

		err = clientJSONConn.Notify(ctx, protocol.MethodTextDocumentDidChange, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{
					URI: testURI,
				},
				Version: 2,
			},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{
				&protocol.TextDocumentContentChangeWholeDocument{
					Text: invalidContent,
				},
			},
		})
		require.NoError(t, err)

		// Wait for updated diagnostics with version 2 and at least one error
		updatedDiagnostics := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			version, _ := p.Version.Get()
			return version == 2 && len(p.Diagnostics) > 0
		})
		require.NotNil(t, updatedDiagnostics)
		version, _ := updatedDiagnostics.Version.Get()
		assert.Equal(t, int32(2), version, "expected diagnostics version to match file version")
		assert.NotEmpty(t, updatedDiagnostics.Diagnostics, "expected diagnostics after introducing syntax error")

		if len(updatedDiagnostics.Diagnostics) > 0 {
			assert.Equal(t, protocol.DiagnosticSeverityError, updatedDiagnostics.Diagnostics[0].Severity)
		}
	})
}

// TestDiagnosticsNoTransitiveLeak verifies that compile errors from a file
// imported by the opened file do not get republished under the opened file's
// URI. Diagnostics carry only a Range (no file path), so a leaked error lands
// at the importing file's same line/column, appearing as an "overlay".
func TestDiagnosticsNoTransitiveLeak(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		importerPath, err := filepath.Abs("testdata/diagnostics/transitive_errors/importer.proto")
		require.NoError(t, err)

		_, testURI, capture := setupLSPServerWithDiagnostics(t, importerPath)

		// Wait for the publish from the asynchronous checks.
		diagnostics := capture.waitForPublishCount(t, testURI, 2)
		require.NotNil(t, diagnostics)

		// broken.proto has an `UnknownType` error at line 7 col 3. If the filter
		// in buildImage regresses, that diagnostic resurfaces against
		// importer.proto at the same (foreign) range.
		for _, d := range diagnostics.Diagnostics {
			assert.NotContains(
				t, d.Message, "UnknownType",
				"diagnostic from broken.proto leaked into importer.proto at %+v: %q",
				d.Range, d.Message,
			)
		}
	})
}

// TestDiagnosticsClearedOnClose verifies that stale diagnostics are cleared from the
// client when a file is closed, reproducing the scenario from
// https://github.com/bufbuild/vscode-buf/issues/626 where lint errors on a deleted file
// continued to show in the editor's Problems panel after the file was removed.
func TestDiagnosticsClearedOnClose(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Use an existing testdata file with a known lint violation (IMPORT_USED)
		// so the workspace is fully configured and RunChecks produces diagnostics.
		protoPath, err := filepath.Abs("testdata/diagnostics/unused_import.proto")
		require.NoError(t, err)

		clientJSONConn, testURI, capture := setupLSPServerWithDiagnostics(t, protoPath)

		ctx := t.Context()

		initial := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			return len(p.Diagnostics) > 0
		})
		require.NotEmpty(t, initial.Diagnostics, "expected lint diagnostics before close")

		err = clientJSONConn.Notify(ctx, protocol.MethodTextDocumentDidClose, &protocol.DidCloseTextDocumentParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: testURI},
		})
		require.NoError(t, err)

		cleared := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			return len(p.Diagnostics) == 0
		})
		assert.Empty(t, cleared.Diagnostics, "stale diagnostics should be cleared after file close")
	})
}

// TestDiagnosticsClearedOnDelete verifies that stale diagnostics are cleared when
// the server receives a workspace/didDeleteFiles notification for a tracked file,
// covering the case where the editor does not send textDocument/didClose first.
func TestDiagnosticsClearedOnDelete(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		protoPath, err := filepath.Abs("testdata/diagnostics/unused_import.proto")
		require.NoError(t, err)

		clientJSONConn, testURI, capture := setupLSPServerWithDiagnostics(t, protoPath)

		ctx := t.Context()

		initial := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			return len(p.Diagnostics) > 0
		})
		require.NotEmpty(t, initial.Diagnostics, "expected lint diagnostics before delete")

		err = clientJSONConn.Notify(ctx, protocol.MethodWorkspaceDidDeleteFiles, &protocol.DeleteFilesParams{
			Files: []protocol.FileDelete{{URI: string(testURI)}},
		})
		require.NoError(t, err)

		cleared := capture.wait(t, testURI, func(p *protocol.PublishDiagnosticsParams) bool {
			return len(p.Diagnostics) == 0
		})
		assert.Empty(t, cleared.Diagnostics, "stale diagnostics should be cleared after file delete")
	})
}

func TestDiagnosticsRefreshedOnDeleteImport(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		workspaceDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "buf.yaml"), []byte("version: v2\n"), 0o600))
		protoPath := filepath.Join(workspaceDir, "a.proto")
		require.NoError(t, os.WriteFile(protoPath, []byte(`syntax = "proto3";

package test.v1;

import "b.proto";

message A {
  B b = 1;
}
`), 0o600))
		importPath := filepath.Join(workspaceDir, "b.proto")
		require.NoError(t, os.WriteFile(importPath, []byte(`syntax = "proto3";

package test.v1;

message B {}
`), 0o600))

		clientJSONConn, testURI, capture := setupLSPServerWithDiagnostics(t, protoPath)

		hasError := func(params *protocol.PublishDiagnosticsParams) bool {
			return slices.ContainsFunc(params.Diagnostics, func(diagnostic protocol.Diagnostic) bool {
				return diagnostic.Severity == protocol.DiagnosticSeverityError
			})
		}
		capture.wait(t, testURI, func(params *protocol.PublishDiagnosticsParams) bool {
			return !hasError(params)
		})

		require.NoError(t, os.Remove(importPath))
		err := clientJSONConn.Notify(t.Context(), protocol.MethodWorkspaceDidDeleteFiles, &protocol.DeleteFilesParams{
			Files: []protocol.FileDelete{{URI: string(uri.File(importPath))}},
		})
		require.NoError(t, err)

		capture.wait(t, testURI, hasError)
	})
}

// diagnosticsCapture captures publishDiagnostics notifications from the LSP server.
type diagnosticsCapture struct {
	protocol.UnimplementedClient

	mu           sync.Mutex
	diagnostics  map[uri.URI]*protocol.PublishDiagnosticsParams
	publishCount map[uri.URI]int
}

func newDiagnosticsCapture() *diagnosticsCapture {
	return &diagnosticsCapture{
		diagnostics:  make(map[uri.URI]*protocol.PublishDiagnosticsParams),
		publishCount: make(map[uri.URI]int),
	}
}

func (dc *diagnosticsCapture) PublishDiagnostics(_ context.Context, params *protocol.PublishDiagnosticsParams) error {
	dc.mu.Lock()
	dc.diagnostics[params.URI] = params
	dc.publishCount[params.URI]++
	dc.mu.Unlock()
	return nil
}

// waitForPublishCount waits until the server is idle, requires that
// diagnostics have been published for fileURI at least count times, and
// returns the most recently published diagnostics.
//
// Opening a file publishes its diagnostics once, then again when the
// asynchronous checks complete.
func (dc *diagnosticsCapture) waitForPublishCount(t *testing.T, fileURI uri.URI, count int) *protocol.PublishDiagnosticsParams {
	t.Helper()

	synctest.Wait()
	dc.mu.Lock()
	defer dc.mu.Unlock()
	require.GreaterOrEqual(t, dc.publishCount[fileURI], count, "expected %d diagnostics publishes", count)
	return dc.diagnostics[fileURI]
}

// wait waits until the server is idle and returns the most recently published
// diagnostics for uri, which must match the predicate.
func (dc *diagnosticsCapture) wait(t *testing.T, uri uri.URI, pred func(*protocol.PublishDiagnosticsParams) bool) *protocol.PublishDiagnosticsParams {
	t.Helper()

	synctest.Wait()
	dc.mu.Lock()
	defer dc.mu.Unlock()
	params := dc.diagnostics[uri]
	require.NotNil(t, params, "expected diagnostics to be published")
	require.True(t, pred(params), "diagnostics do not match predicate: %+v", params.Diagnostics)
	return params
}
