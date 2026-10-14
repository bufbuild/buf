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

// This test is in package buflsp rather than buflsp_test because no request is
// known to make the server panic; it wraps a handler that does.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
)

func TestRecoverPanic(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// The handler goroutines log after replying, so they log nowhere rather than
	// through t, which panics once the test has finished.
	l := &lsp{logger: slog.New(slog.DiscardHandler)}
	l.initParams.Store(&protocol.InitializeParams{})
	handler := func(_ context.Context, req *jsonrpc2.Request) (any, error) {
		if strings.HasPrefix(req.Method(), "panic") {
			panic("boom")
		}
		return "pong", nil
	}
	serverStream, clientStream := jsonrpc2.NewChannelStreamPair(0)
	server := jsonrpc2.NewConn(serverStream)
	server.Go(ctx, l.wrapHandler(handler))
	t.Cleanup(func() { _ = server.Close() })

	client := jsonrpc2.NewConn(clientStream)
	client.Go(ctx, jsonrpc2.MethodNotFoundHandler)
	t.Cleanup(func() { _ = client.Close() })

	// A call that panics is answered with an internal error.
	_, err := client.Call(ctx, "panicCall", nil, nil)
	var rpcErr *jsonrpc2.Error
	require.True(t, errors.As(err, &rpcErr), "got %v", err)
	assert.Equal(t, jsonrpc2.InternalError, rpcErr.Code)
	assert.Equal(t, "panicCall panicked: boom", rpcErr.Message)

	// A notification that panics is dropped.
	require.NoError(t, client.Notify(ctx, "panicNotify", nil))

	// The server goes on handling requests after both.
	var got string
	_, err = client.Call(ctx, "ping", nil, &got)
	require.NoError(t, err)
	assert.Equal(t, "pong", got)
}
