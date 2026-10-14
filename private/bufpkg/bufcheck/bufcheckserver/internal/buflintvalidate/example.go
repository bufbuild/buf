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

package buflintvalidate

import (
	"fmt"
	"slices"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"buf.build/go/protovalidate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	exampleFilePath    = "buf/lint/validate/example.proto"
	examplePackageName = "buf.lint.validate.example"
	exampleMessageName = "Example"
)

// exampleFieldDescriptor returns a copy of fieldDescriptor that is the only
// field of its message.
//
// protovalidate compiles every rule on a message, and on each message type it
// embeds, the first time it validates that message type. Validating example
// values against a message with only the field being checked compiles only
// that field's rules.
//
// The copy keeps the field's number, type, presence, and rules. If the field
// is part of a message oneof rule, the copy's rules have
// [validate.Ignore_IGNORE_IF_ZERO_VALUE] set, as protovalidate does for the
// original field.
func (c *Checker) exampleFieldDescriptor(fieldDescriptor protoreflect.FieldDescriptor) (protoreflect.FieldDescriptor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if exampleFieldDescriptor, ok := c.exampleFieldDescriptors[fieldDescriptor]; ok {
		return exampleFieldDescriptor, nil
	}
	parentFile := fieldDescriptor.ParentFile()
	exampleFile, err := c.exampleFileForFile(parentFile)
	if err != nil {
		return nil, err
	}
	fieldProto := protodesc.ToFieldDescriptorProto(fieldDescriptor)
	if err := setIgnoreIfInMessageOneof(fieldProto, fieldDescriptor); err != nil {
		return nil, err
	}
	messageProto := &descriptorpb.DescriptorProto{
		Name:  new(exampleMessageName),
		Field: []*descriptorpb.FieldDescriptorProto{fieldProto},
	}
	if oneof := fieldDescriptor.ContainingOneof(); oneof != nil {
		fieldProto.OneofIndex = proto.Int32(0)
		messageProto.OneofDecl = []*descriptorpb.OneofDescriptorProto{
			{Name: new(string(oneof.Name()))},
		}
	}
	if fieldDescriptor.IsMap() {
		mapEntryProto := protodesc.ToDescriptorProto(fieldDescriptor.Message())
		messageProto.NestedType = []*descriptorpb.DescriptorProto{mapEntryProto}
		fieldProto.TypeName = new("." + examplePackageName + "." + exampleMessageName + "." + mapEntryProto.GetName())
	}
	fileProto := proto.CloneOf(exampleFile.fileProto)
	fileProto.MessageType = []*descriptorpb.DescriptorProto{messageProto}
	fileDescriptor, err := protodesc.NewFile(fileProto, exampleFile.files)
	if err != nil {
		return nil, err
	}
	exampleFieldDescriptor := fileDescriptor.Messages().Get(0).Fields().Get(0)
	c.exampleFieldDescriptors[fieldDescriptor] = exampleFieldDescriptor
	return exampleFieldDescriptor, nil
}

// exampleFile holds what is shared by the example messages for the fields of
// one file.
type exampleFile struct {
	// fileProto is the example file without its message. It has the syntax,
	// edition, and options of the original file, and imports the original
	// file and its imports.
	fileProto *descriptorpb.FileDescriptorProto
	// files holds the original file and its transitive imports.
	files *protoregistry.Files
}

// exampleFileForFile returns the exampleFile for fileDescriptor. c.mu must be
// held.
func (c *Checker) exampleFileForFile(fileDescriptor protoreflect.FileDescriptor) (*exampleFile, error) {
	if exampleFile, ok := c.exampleFiles[fileDescriptor.Path()]; ok {
		return exampleFile, nil
	}
	files := &protoregistry.Files{}
	for _, typeDesc := range transitiveFileDescriptors(fileDescriptor) {
		transitiveFileDescriptor, ok := typeDesc.(protoreflect.FileDescriptor)
		if !ok {
			return nil, fmt.Errorf("unexpected type descriptor %T", typeDesc)
		}
		if err := files.RegisterFile(transitiveFileDescriptor); err != nil {
			return nil, err
		}
	}
	fileProto := protodesc.ToFileDescriptorProto(fileDescriptor)
	exampleFile := &exampleFile{
		fileProto: &descriptorpb.FileDescriptorProto{
			Name:       new(exampleFilePath),
			Package:    new(examplePackageName),
			Dependency: append([]string{fileDescriptor.Path()}, fileProto.GetDependency()...),
			Syntax:     fileProto.Syntax,
			Edition:    fileProto.Edition,
			Options:    fileProto.GetOptions(),
		},
		files: files,
	}
	c.exampleFiles[fileDescriptor.Path()] = exampleFile
	return exampleFile, nil
}

func setIgnoreIfInMessageOneof(fieldProto *descriptorpb.FieldDescriptorProto, fieldDescriptor protoreflect.FieldDescriptor) error {
	messageRules, err := protovalidate.ResolveMessageRules(fieldDescriptor.ContainingMessage())
	if err != nil {
		return err
	}
	inMessageOneof := slices.ContainsFunc(messageRules.GetOneof(), func(oneofRule *validate.MessageOneofRule) bool {
		return slices.Contains(oneofRule.GetFields(), string(fieldDescriptor.Name()))
	})
	if !inMessageOneof {
		return nil
	}
	fieldRules, err := protovalidate.ResolveFieldRules(fieldDescriptor)
	if err != nil {
		return err
	}
	if fieldRules == nil || fieldRules.HasIgnore() {
		return nil
	}
	fieldRules = proto.CloneOf(fieldRules)
	fieldRules.SetIgnore(validate.Ignore_IGNORE_IF_ZERO_VALUE)
	if fieldProto.Options == nil {
		fieldProto.Options = &descriptorpb.FieldOptions{}
	}
	proto.SetExtension(fieldProto.Options, validate.E_Field, fieldRules)
	return nil
}
