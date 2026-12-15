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

package internal

import (
	"strings"
	"testing"

	webhookv1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/webhook/v1"
	"buf.build/go/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWebhookEventTypesDeduplicates(t *testing.T) {
	t.Parallel()
	// Event types must be unique in requests.
	webhookEventTypes, err := ParseWebhookEventTypes([]string{
		"EVENT_TYPE_MODULE_COMMITS_PUSHED",
		"EVENT_TYPE_MODULES_CREATED",
		"EVENT_TYPE_MODULE_COMMITS_PUSHED",
	})
	require.NoError(t, err)
	assert.Equal(
		t,
		[]webhookv1.EventType{
			webhookv1.EventType_EVENT_TYPE_MODULE_COMMITS_PUSHED,
			webhookv1.EventType_EVENT_TYPE_MODULES_CREATED,
		},
		webhookEventTypes,
	)
}

func TestReadSigningSecretFile(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name    string
		input   string
		want    string
		wantErr string
	}{
		{name: "min", input: strings.Repeat("a", 16), want: strings.Repeat("a", 16)},
		{name: "max", input: strings.Repeat("a", 256), want: strings.Repeat("a", 256)},
		{name: "trailing_newlines", input: strings.Repeat("a", 16) + "\r\n\n", want: strings.Repeat("a", 16)},
		{name: "empty", input: "\n", wantErr: "is empty"},
		{name: "too_short", input: strings.Repeat("a", 15) + "\n", wantErr: "must be 16 to 256 bytes, got 15"},
		{name: "too_long", input: strings.Repeat("a", 257), wantErr: "must be 16 to 256 bytes, got 257"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			signingSecret, err := ReadSigningSecretFile(
				app.NewStdinContainer(strings.NewReader(testCase.input)),
				"-",
			)
			if testCase.wantErr != "" {
				assert.ErrorContains(t, err, testCase.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, testCase.want, string(signingSecret))
		})
	}
}
