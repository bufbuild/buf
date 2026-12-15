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

// Package bufprotovalidate contains protovalidate helpers shared by lint and
// the LSP.
package bufprotovalidate

import (
	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"cel.dev/cel-go/cel"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// StandardRulesCELType returns the CEL type of `this` in a predefined rule
// extending rulesName, a standard rules message such as
// buf.validate.StringRules, or nil if rulesName is not one.
func StandardRulesCELType(rulesName protoreflect.FullName) *cel.Type {
	return standardRulesCELTypes[rulesName]
}

// standardRulesCELTypes are the CEL types of `this` in a predefined rule, keyed
// by the standard rules message the rule extends.
var standardRulesCELTypes = map[protoreflect.FullName]*cel.Type{
	messageName(&validate.AnyRules{}):      cel.AnyType,
	messageName(&validate.BoolRules{}):     cel.BoolType,
	messageName(&validate.BytesRules{}):    cel.BytesType,
	messageName(&validate.StringRules{}):   cel.StringType,
	messageName(&validate.Int32Rules{}):    cel.IntType,
	messageName(&validate.Int64Rules{}):    cel.IntType,
	messageName(&validate.SInt32Rules{}):   cel.IntType,
	messageName(&validate.SInt64Rules{}):   cel.IntType,
	messageName(&validate.SFixed32Rules{}): cel.IntType,
	messageName(&validate.SFixed64Rules{}): cel.IntType,
	messageName(&validate.EnumRules{}):     cel.IntType,
	messageName(&validate.UInt32Rules{}):   cel.UintType,
	messageName(&validate.UInt64Rules{}):   cel.UintType,
	messageName(&validate.Fixed32Rules{}):  cel.UintType,
	messageName(&validate.Fixed64Rules{}):  cel.UintType,
	messageName(&validate.FloatRules{}):    cel.DoubleType,
	messageName(&validate.DoubleRules{}):   cel.DoubleType,
	// The keys and values of a map, and the items of a repeated field, have
	// rules of their own, so the rules for the whole field use dyn.
	messageName(&validate.MapRules{}):       cel.MapType(cel.DynType, cel.DynType),
	messageName(&validate.RepeatedRules{}):  cel.ListType(cel.DynType),
	messageName(&validate.DurationRules{}):  cel.DurationType,
	messageName(&validate.TimestampRules{}): cel.TimestampType,
	messageName(&validate.FieldMaskRules{}): cel.ObjectType(string(messageName(&fieldmaskpb.FieldMask{}))),
}

func messageName(message proto.Message) protoreflect.FullName {
	return message.ProtoReflect().Descriptor().FullName()
}
