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

package bufcli

import (
	"errors"
	"fmt"
	"strings"

	modulev1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/module/v1"
	ownerv1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/owner/v1"
	webhookv1 "buf.build/gen/go/bufbuild/registry/protocolbuffers/go/buf/registry/webhook/v1"
	"github.com/bufbuild/buf/private/bufpkg/bufparse"
	"github.com/bufbuild/buf/private/pkg/netext"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ParseWebhookScope parses a webhook scope from a string in the form "registry",
// "registry/organization", or "registry/organization/module".
//
// It returns the registry and a WebhookScopeRef for the instance, organization,
// or module respectively.
func ParseWebhookScope(webhookScopeString string) (string, *webhookv1.WebhookScopeRef, error) {
	switch strings.Count(webhookScopeString, "/") {
	case 0:
		registry := strings.TrimSpace(webhookScopeString)
		if registry == "" {
			return "", nil, newInvalidWebhookScopeError(webhookScopeString, errors.New("registry is empty"))
		}
		if _, err := netext.ValidateHostname(registry); err != nil {
			return "", nil, newInvalidWebhookScopeError(webhookScopeString, err)
		}
		return registry, &webhookv1.WebhookScopeRef{
			Value: &webhookv1.WebhookScopeRef_Instance_{
				Instance: &webhookv1.WebhookScopeRef_Instance{},
			},
		}, nil
	case 1:
		moduleOwner, err := ParseModuleOwner(webhookScopeString)
		if err != nil {
			return "", nil, newInvalidWebhookScopeError(webhookScopeString, err)
		}
		return moduleOwner.Registry(), &webhookv1.WebhookScopeRef{
			Value: &webhookv1.WebhookScopeRef_OrganizationRef{
				OrganizationRef: &ownerv1.OrganizationRef{
					Value: &ownerv1.OrganizationRef_Name{
						Name: moduleOwner.Owner(),
					},
				},
			},
		}, nil
	case 2:
		moduleFullName, err := bufparse.ParseFullName(webhookScopeString)
		if err != nil {
			return "", nil, newInvalidWebhookScopeError(webhookScopeString, err)
		}
		return moduleFullName.Registry(), &webhookv1.WebhookScopeRef{
			Value: &webhookv1.WebhookScopeRef_ModuleRef{
				ModuleRef: &modulev1.ModuleRef{
					Value: &modulev1.ModuleRef_Name_{
						Name: &modulev1.ModuleRef_Name{
							Owner:  moduleFullName.Owner(),
							Module: moduleFullName.Name(),
						},
					},
				},
			},
		}, nil
	default:
		return "", nil, newInvalidWebhookScopeError(webhookScopeString, nil)
	}
}

// NewWebhookRef returns a WebhookRef for either a webhook name within the
// scope, or a webhook id. Exactly one of webhookName and webhookID must be set.
func NewWebhookRef(
	webhookScopeRef *webhookv1.WebhookScopeRef,
	webhookName string,
	webhookID string,
) (*webhookv1.WebhookRef, error) {
	switch {
	case webhookName != "" && webhookID != "":
		return nil, errors.New("only one of webhook name or id may be set")
	case webhookName != "":
		return &webhookv1.WebhookRef{
			Value: &webhookv1.WebhookRef_Name_{
				Name: &webhookv1.WebhookRef_Name{
					ScopeRef: webhookScopeRef,
					Name:     webhookName,
				},
			},
		}, nil
	case webhookID != "":
		return &webhookv1.WebhookRef{
			Value: &webhookv1.WebhookRef_Id{
				Id: webhookID,
			},
		}, nil
	default:
		return nil, errors.New("one of webhook name or id must be set")
	}
}

// ParseWebhookEventType parses a webhook event type from its flag value, the
// lowercase enum value name without the "EVENT_TYPE_" prefix, such as
// "module_commits_pushed".
//
// Only event types that a webhook can subscribe to are accepted.
func ParseWebhookEventType(webhookEventTypeString string) (webhookv1.EventType, error) {
	enumValueDescriptors := webhookv1.EventType(0).Descriptor().Values()
	for i := range enumValueDescriptors.Len() {
		enumValueDescriptor := enumValueDescriptors.Get(i)
		webhookEventType := webhookv1.EventType(enumValueDescriptor.Number())
		if isSubscribableWebhookEventType(webhookEventType) &&
			webhookEventTypeFlagValue(enumValueDescriptor) == webhookEventTypeString {
			return webhookEventType, nil
		}
	}
	return 0, fmt.Errorf(
		"unknown webhook event type %q: must be one of %s",
		webhookEventTypeString,
		strings.Join(WebhookEventTypeStrings(), ", "),
	)
}

// WebhookEventTypeStrings returns the flag values of the webhook event types
// that a webhook can subscribe to.
func WebhookEventTypeStrings() []string {
	enumValueDescriptors := webhookv1.EventType(0).Descriptor().Values()
	var webhookEventTypeStrings []string
	for i := range enumValueDescriptors.Len() {
		enumValueDescriptor := enumValueDescriptors.Get(i)
		if !isSubscribableWebhookEventType(webhookv1.EventType(enumValueDescriptor.Number())) {
			continue
		}
		webhookEventTypeStrings = append(webhookEventTypeStrings, webhookEventTypeFlagValue(enumValueDescriptor))
	}
	return webhookEventTypeStrings
}

// *** PRIVATE ***

func newInvalidWebhookScopeError(webhookScopeString string, err error) error {
	const message = "invalid webhook scope %q: must be in the form registry, registry/organization, or registry/organization/module"
	if err != nil {
		return fmt.Errorf(message+": %w", webhookScopeString, err)
	}
	return fmt.Errorf(message, webhookScopeString)
}

func webhookEventTypeFlagValue(enumValueDescriptor protoreflect.EnumValueDescriptor) string {
	return strings.ToLower(strings.TrimPrefix(string(enumValueDescriptor.Name()), "EVENT_TYPE_"))
}

func isSubscribableWebhookEventType(webhookEventType webhookv1.EventType) bool {
	switch webhookEventType {
	case webhookv1.EventType_EVENT_TYPE_UNSPECIFIED, webhookv1.EventType_EVENT_TYPE_PING:
		return false
	default:
		return true
	}
}
