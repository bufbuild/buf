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

package bufprint

import (
	"testing"

	webhookv1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/webhook/v1"
	"github.com/stretchr/testify/assert"
)

func TestNewWebhookEntityEventTypes(t *testing.T) {
	t.Parallel()
	webhook := webhookv1.Webhook_builder{
		EventTypes: []webhookv1.EventType{
			webhookv1.EventType_EVENT_TYPE_MODULE_COMMITS_PUSHED,
			webhookv1.EventType_EVENT_TYPE_MODULES_CREATED,
		},
	}.Build()
	entity, ok := NewWebhookEntity(webhook, "buf.build").(outputWebhook)
	assert.True(t, ok)
	// JSON output uses the enum value names, and text output uses the flag values.
	assert.Equal(t, []string{"EVENT_TYPE_MODULE_COMMITS_PUSHED", "EVENT_TYPE_MODULES_CREATED"}, entity.EventTypes)
	assert.Equal(t, "module_commits_pushed,modules_created", entity.EventTypesText)
}
