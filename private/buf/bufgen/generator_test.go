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

package bufgen

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bufbuild/buf/private/bufpkg/bufimage"
	"github.com/bufbuild/buf/private/pkg/protoencoding"
	"github.com/bufbuild/buf/private/pkg/storage/storageos"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestWriteFileDescriptorSet(t *testing.T) {
	t.Parallel()

	comment := " Foo represents a test message.\n"
	imageFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:    new("foo/v1/foo.proto"),
			Package: new("foo.v1"),
			Syntax:  new("proto3"),
			MessageType: []*descriptorpb.DescriptorProto{
				{
					Name: new("Foo"),
				},
			},
			SourceCodeInfo: &descriptorpb.SourceCodeInfo{
				Location: []*descriptorpb.SourceCodeInfo_Location{
					{
						Path:            []int32{4, 0},
						LeadingComments: &comment,
					},
				},
			},
		},
		nil,
		uuid.UUID{},
		"foo/v1/foo.proto",
		"foo/v1/foo.proto",
		false,
		false,
		nil,
	)
	require.NoError(t, err)
	image, err := bufimage.NewImage([]bufimage.ImageFile{imageFile})
	require.NoError(t, err)

	gen := &generator{
		logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		storageosProvider: storageos.NewProvider(),
	}
	baseOutDir := t.TempDir()
	relOutPath := filepath.ToSlash(filepath.Join("nested", "fds", "descriptors.binpb"))

	require.NoError(
		t,
		gen.writeFileDescriptorSet(t.Context(), []bufimage.Image{image}, baseOutDir, relOutPath),
	)

	fullOutPath := filepath.Join(baseOutDir, "nested", "fds", "descriptors.binpb")
	data, err := os.ReadFile(fullOutPath)
	require.NoError(t, err)

	fds := &descriptorpb.FileDescriptorSet{}
	require.NoError(t, protoencoding.NewWireUnmarshaler(nil).Unmarshal(data, fds))
	require.Len(t, fds.GetFile(), 1)
	assert.Equal(t, "foo/v1/foo.proto", fds.GetFile()[0].GetName())
	require.Len(t, fds.GetFile()[0].GetSourceCodeInfo().GetLocation(), 1)
	assert.Equal(t, comment, fds.GetFile()[0].GetSourceCodeInfo().GetLocation()[0].GetLeadingComments())

	// Re-running with identical descriptor content preserves mtime.
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(fullOutPath, past, past))
	require.NoError(
		t,
		gen.writeFileDescriptorSet(t.Context(), []bufimage.Image{image}, baseOutDir, relOutPath),
	)
	info, err := os.Stat(fullOutPath)
	require.NoError(t, err)
	assert.Equal(t, past.Truncate(time.Second), info.ModTime().Truncate(time.Second))
}

func TestImagesToFileDescriptorSetMultipleImages(t *testing.T) {
	t.Parallel()

	commonImportFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:    new("common/v1/common.proto"),
			Package: new("common.v1"),
			Syntax:  new("proto3"),
		},
		nil,
		uuid.UUID{},
		"common/v1/common.proto",
		"common/v1/common.proto",
		true,
		false,
		nil,
	)
	require.NoError(t, err)
	serviceFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:       new("service/v1/service.proto"),
			Package:    new("service.v1"),
			Syntax:     new("proto3"),
			Dependency: []string{"common/v1/common.proto"},
		},
		nil,
		uuid.UUID{},
		"service/v1/service.proto",
		"service/v1/service.proto",
		false,
		false,
		nil,
	)
	require.NoError(t, err)
	imageA, err := bufimage.NewImage([]bufimage.ImageFile{commonImportFile, serviceFile})
	require.NoError(t, err)

	commonTargetComment := " Targeted common file comment.\n"
	commonTargetFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:    new("common/v1/common.proto"),
			Package: new("common.v1"),
			Syntax:  new("proto3"),
			SourceCodeInfo: &descriptorpb.SourceCodeInfo{
				Location: []*descriptorpb.SourceCodeInfo_Location{
					{
						Path:            []int32{2},
						LeadingComments: &commonTargetComment,
					},
				},
			},
		},
		nil,
		uuid.UUID{},
		"common/v1/common.proto",
		"common/v1/common.proto",
		false,
		false,
		nil,
	)
	require.NoError(t, err)
	extraOptFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:    new("opt/v1/opt.proto"),
			Package: new("opt.v1"),
			Syntax:  new("proto3"),
		},
		nil,
		uuid.UUID{},
		"opt/v1/opt.proto",
		"opt/v1/opt.proto",
		true,
		false,
		nil,
	)
	require.NoError(t, err)
	consumerFile, err := bufimage.NewImageFile(
		&descriptorpb.FileDescriptorProto{
			Name:             new("consumer/v1/consumer.proto"),
			Package:          new("consumer.v1"),
			Syntax:           new("proto3"),
			Dependency:       []string{"common/v1/common.proto"},
			OptionDependency: []string{"opt/v1/opt.proto"},
		},
		nil,
		uuid.UUID{},
		"consumer/v1/consumer.proto",
		"consumer/v1/consumer.proto",
		false,
		false,
		nil,
	)
	require.NoError(t, err)
	imageB, err := bufimage.NewImage([]bufimage.ImageFile{commonTargetFile, extraOptFile, consumerFile})
	require.NoError(t, err)

	fds := imagesToFileDescriptorSet([]bufimage.Image{imageA, imageB})
	require.Len(t, fds.GetFile(), 4)
	assert.Equal(
		t,
		[]string{
			"common/v1/common.proto",
			"service/v1/service.proto",
			"opt/v1/opt.proto",
			"consumer/v1/consumer.proto",
		},
		[]string{
			fds.GetFile()[0].GetName(),
			fds.GetFile()[1].GetName(),
			fds.GetFile()[2].GetName(),
			fds.GetFile()[3].GetName(),
		},
	)
	require.Len(t, fds.GetFile()[0].GetSourceCodeInfo().GetLocation(), 1)
	assert.Equal(
		t,
		commonTargetComment,
		fds.GetFile()[0].GetSourceCodeInfo().GetLocation()[0].GetLeadingComments(),
	)
}
