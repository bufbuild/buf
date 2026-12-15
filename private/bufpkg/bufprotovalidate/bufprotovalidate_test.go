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

package bufprotovalidate

import (
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"github.com/stretchr/testify/assert"
)

func TestStandardRulesCELType(t *testing.T) {
	t.Parallel()
	// Every standard rules message, the message types of the FieldRules type
	// oneof, has a CEL type for `this`.
	fields := (&validate.FieldRules{}).ProtoReflect().Descriptor().Oneofs().ByName("type").Fields()
	for i := range fields.Len() {
		rulesName := fields.Get(i).Message().FullName()
		assert.NotNil(t, StandardRulesCELType(rulesName), "no CEL type for %s", rulesName)
	}
	assert.Nil(t, StandardRulesCELType((&validate.FieldRules{}).ProtoReflect().Descriptor().FullName()))
}
