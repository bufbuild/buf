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

package webhooklist

import (
	"testing"

	webhookv1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/webhook/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWebhookScopeTypes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"instance", "organization", "module"}, allWebhookScopeTypeStrings())

	webhookScopeTypes, err := parseWebhookScopeTypes([]string{"organization", "module"})
	require.NoError(t, err)
	assert.Equal(
		t,
		[]webhookv1.WebhookScopeType{
			webhookv1.WebhookScopeType_WEBHOOK_SCOPE_TYPE_ORGANIZATION,
			webhookv1.WebhookScopeType_WEBHOOK_SCOPE_TYPE_MODULE,
		},
		webhookScopeTypes,
	)

	for _, invalid := range []string{"", "unspecified", "ORGANIZATION", "WEBHOOK_SCOPE_TYPE_ORGANIZATION"} {
		_, err := parseWebhookScopeTypes([]string{invalid})
		assert.ErrorContains(t, err, "unknown webhook scope type", "input %q", invalid)
	}
}
