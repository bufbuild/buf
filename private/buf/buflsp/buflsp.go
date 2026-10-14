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

// Package buflsp implements a language server for Protobuf.
//
// The main entry-point of this package is the Serve() function, which creates a new LSP server.
package buflsp

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"buf.build/go/app/appext"
	"buf.build/go/standard/xlog/xslog"
	"github.com/bufbuild/buf/private/buf/bufctl"
	"github.com/bufbuild/buf/private/bufpkg/bufmodule"
	"github.com/bufbuild/buf/private/pkg/normalpath"
	"github.com/bufbuild/buf/private/pkg/osext"
	"github.com/bufbuild/buf/private/pkg/storage"
	"github.com/bufbuild/buf/private/pkg/wasm"
	"github.com/bufbuild/protocompile/experimental/incremental"
	"github.com/bufbuild/protocompile/experimental/ir"
	"github.com/bufbuild/protocompile/experimental/source"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// CuratedPluginVersionProvider checks for the latest version of a BSR-hosted curated plugin.
type CuratedPluginVersionProvider interface {
	// GetLatestVersion returns the latest semver version string for the plugin,
	// or an empty string if the plugin is unknown or has no published versions.
	GetLatestVersion(ctx context.Context, registry, owner, plugin string) (string, error)
}

// ServeOption is an option for Serve.
type ServeOption func(*lsp)

// WithConfigOverride sets the buf.yaml file or data used to configure every
// workspace, in place of any buf.yaml found on disk.
//
// When set, workspaces are resolved from the client's workspace root folder
// containing the file, matching the behavior of the --config flag on other
// commands run from that folder.
func WithConfigOverride(configOverride string) ServeOption {
	return func(lsp *lsp) {
		lsp.configOverride = configOverride
	}
}

// Serve spawns a new LSP server, listening on the given stream.
//
// Returns a context for managing the server.
func Serve(
	ctx context.Context,
	bufVersion string,
	wktBucket storage.ReadBucket,
	container appext.Container,
	controller bufctl.Controller,
	wasmRuntime wasm.Runtime,
	stream jsonrpc2.Stream,
	queryExecutor *incremental.Executor,
	moduleKeyProvider bufmodule.ModuleKeyProvider,
	graphProvider bufmodule.GraphProvider,
	curatedPluginVersionProvider CuratedPluginVersionProvider,
	options ...ServeOption,
) (jsonrpc2.Conn, error) {
	logger := container.Logger()
	logger = logger.With(slog.String("buf_version", bufVersion))
	logger.Info("starting LSP server")

	// readCtx is cancelled when reading from the stream fails.
	readCtx, readCancel := context.WithCancel(ctx)
	conn := jsonrpc2.NewConn(newReadCancelStream(stream, readCancel), jsonrpc2.WithCodec(lspCodec{}))
	// connCtx is a context scoped to the connection's lifetime. It is cancelled
	// when the connection is done (or when readCtx is cancelled), so that
	// background goroutines (e.g. RunChecks) do not outlive the connection.
	connCtx, connCancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-readCtx.Done():
		case <-conn.Done():
		}
		connCancel()
	}()
	lsp := &lsp{
		conn: conn,
		// The ClientDispatcher does not log calls, so we wrap the connection to
		// log them ourselves.
		client:                       protocol.ClientDispatcher(&connWrapper{Conn: conn, logger: logger}),
		container:                    container,
		logger:                       logger,
		bufVersion:                   bufVersion,
		controller:                   controller,
		wasmRuntime:                  wasmRuntime,
		wktBucket:                    wktBucket,
		queryExecutor:                queryExecutor,
		opener:                       source.NewMap(nil),
		irSession:                    new(ir.Session),
		connCtx:                      connCtx,
		connCancel:                   connCancel,
		moduleKeyProvider:            moduleKeyProvider,
		graphProvider:                graphProvider,
		curatedPluginVersionProvider: curatedPluginVersionProvider,
	}
	for _, option := range options {
		option(lsp)
	}
	lsp.fileManager = newFileManager(lsp)
	lsp.workspaceManager = newWorkspaceManager(lsp)
	lsp.referenceIndex = newReferenceIndex()
	lsp.bufYAMLManager = newBufYAMLManager(lsp)
	lsp.bufGenYAMLManager = newBufGenYAMLManager(lsp)
	lsp.bufPolicyYAMLManager = newBufPolicyYAMLManager()
	lsp.bufLockManager = newBufLockManager()
	off := protocol.TraceValueOff
	lsp.traceValue.Store(&off)

	handler, err := lsp.newHandler()
	if err != nil {
		return nil, err
	}
	conn.Go(readCtx, handler)
	return conn, nil
}

// *** PRIVATE ***

// lsp contains all of the LSP server's state. (I.e., it is the "god class" the protocol requires
// that we implement).
//
// This type does not implement protocol.Server; see server.go for that.
// This type contains all the necessary book-keeping for keeping the server running.
// Its handler methods are not defined in buflsp.go; they are defined in other files, grouped
// according to the groupings in
type lsp struct {
	conn       jsonrpc2.Conn
	client     protocol.Client
	container  appext.Container
	connCtx    context.Context    // cancelled when the connection is done
	connCancel context.CancelFunc // cancels connCtx

	logger               *slog.Logger
	bufVersion           string // buf version, set at server creation
	controller           bufctl.Controller
	wasmRuntime          wasm.Runtime
	fileManager          *fileManager
	workspaceManager     *workspaceManager
	referenceIndex       *referenceIndex
	bufYAMLManager       *bufYAMLManager
	bufGenYAMLManager    *bufGenYAMLManager
	bufPolicyYAMLManager *bufPolicyYAMLManager
	bufLockManager       *bufLockManager
	queryExecutor        *incremental.Executor
	opener               source.Map
	irSession            *ir.Session
	wktBucket            storage.ReadBucket
	shutdown             bool

	// moduleKeyProvider resolves module refs to their latest commits (BSR).
	moduleKeyProvider bufmodule.ModuleKeyProvider
	// graphProvider resolves transitive dependencies for a set of module keys.
	graphProvider bufmodule.GraphProvider
	// curatedPluginVersionProvider checks for the latest version of curated plugins (BSR).
	curatedPluginVersionProvider CuratedPluginVersionProvider
	// configOverride is the buf.yaml file or data to use for all workspaces.
	// If empty, the buf.yaml is discovered from disk.
	configOverride string

	lock sync.Mutex

	// These are atomics, because they are read often and written to
	// almost never, but potentially concurrently. Having them side-by-side
	// is fine; they are almost never written to so false sharing is not a
	// concern.
	initParams atomic.Pointer[protocol.InitializeParams]
	traceValue atomic.Pointer[protocol.TraceValue]
}

// init performs *actual* initialization of the server. This is called by Initialize().
//
// It may only be called once for a given server.
func (l *lsp) init(_ context.Context, params *protocol.InitializeParams) error {
	if l.initParams.Load() != nil {
		return fmt.Errorf("called the %q method more than once", protocol.MethodInitialize)
	}
	l.initParams.Store(params)

	// TODO: set up logging. We need to forward everything from server.logger through to
	// the client, if tracing is turned on. The right way to do this is with an extra
	// goroutine and some channels.

	return nil
}

// rootDirPathForFile returns the client's root folder that contains fileName.
//
// The deepest matching workspace folder is used, falling back to the root URI
// and then the current working directory. Paths are normalized like file URIs
// so they share a prefix with fileName.
func (l *lsp) rootDirPathForFile(fileName string) (string, error) {
	var rootURIs []uri.URI
	if params := l.initParams.Load(); params != nil {
		workspaceFolders, _ := params.WorkspaceFolders.Get()
		for _, workspaceFolder := range workspaceFolders {
			rootURIs = append(rootURIs, workspaceFolder.URI)
		}
		if params.RootURI != nil && *params.RootURI != "" {
			rootURIs = append(rootURIs, *params.RootURI)
		}
	}
	var rootDirPath string
	for _, rootURI := range rootURIs {
		dirPath := normalizeURI(rootURI).FsPath()
		if len(dirPath) > len(rootDirPath) && normalpath.EqualsOrContainsPath(
			normalpath.Normalize(dirPath),
			normalpath.Normalize(fileName),
			normalpath.Absolute,
		) {
			rootDirPath = dirPath
		}
	}
	if rootDirPath != "" {
		return rootDirPath, nil
	}
	workingDirPath, err := osext.Getwd()
	if err != nil {
		return "", err
	}
	return FilePathToURI(workingDirPath).FsPath(), nil
}

// newHandler constructs an RPC handler that wraps the default one from jsonrpc2. This allows us
// to inject debug logging, tracing, and timeouts to requests.
func (l *lsp) newHandler() (jsonrpc2.Handler, error) {
	server, err := newServer(l)
	if err != nil {
		return nil, err
	}
	return l.wrapHandler(protocol.ServerHandler(server, jsonrpc2.MethodNotFoundHandler)), nil
}

// wrapHandler wraps actual so that each request is handled in turn on a goroutine of its
// own, under the server's lock, with logging, and with a panic answered as an internal error
// rather than failing the connection.
func (l *lsp) wrapHandler(actual jsonrpc2.Handler) jsonrpc2.Handler {
	// [protocol.CancelHandler] intercepts $/cancelRequest notifications from the client and
	// cancels the context of the matching in-flight request. It must wrap orderedAsyncHandler
	// so that cancellation is processed on the read loop, even while other messages are
	// queued, and the cancellable context is the one running inside each spawned goroutine.
	handler := protocol.CancelHandler(orderedAsyncHandler(func(ctx context.Context, req *jsonrpc2.Request) (result any, err error) {
		method := req.Method()
		defer l.recoverPanic(method, &result, &err)
		l.logger.Debug(
			"handling request",
			slog.String("method", method),
		)
		defer xslog.DebugProfile(
			l.logger,
			slog.String("method", method),
		)()

		if method != protocol.MethodInitialize && l.initParams.Load() == nil {
			// Verify that the server has been initialized if this isn't the initialization
			// request.
			return nil, fmt.Errorf("the first call to the server must be the %q method", protocol.MethodInitialize)
		}
		l.lock.Lock()
		defer l.lock.Unlock()
		return actual(ctx, req)
	}))
	return func(ctx context.Context, req *jsonrpc2.Request) (any, error) {
		result, err := handler(ctx, req)
		// req.Method may borrow the read buffer until the request is released
		// with jsonrpc2.Async, so read it after the handler returns.
		l.logResponse(req.Method(), err)
		if !req.IsCall() {
			// jsonrpc2 closes the connection if a notification handler
			// returns an error. That includes the error protocol.CancelHandler
			// returns for a bad $/cancelRequest. The error is logged, so drop
			// it.
			return nil, nil
		}
		return result, err
	}
}

// recoverPanic recovers a panic in handling a request for method, which jsonrpc2 would
// otherwise answer by failing the connection and so ending the session. The panic and its
// stack are logged, and *result and *err are set to answer the request with an internal
// error.
func (l *lsp) recoverPanic(method string, result *any, err *error) {
	r := recover()
	if r == nil {
		return
	}
	l.logger.Error(
		"panic while handling request",
		slog.String("method", method),
		slog.Any("panic", r),
		slog.String("stack", string(debug.Stack())),
	)
	*result = nil
	*err = jsonrpc2.Errorf(jsonrpc2.InternalError, "%s panicked: %v", method, r)
}
