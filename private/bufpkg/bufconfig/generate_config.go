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

package bufconfig

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"buf.build/go/standard/xslices"
)

// GenerateConfig is a generation configuration.
type GenerateConfig interface {
	// CleanPluginOuts is whether to delete the output directories, zip files, or jar files before
	// generation is run.
	CleanPluginOuts() bool
	// FileDescriptorSetOut returns the output file path for the FileDescriptorSet, if configured.
	// This will always be empty in v1beta1 and v1.
	FileDescriptorSetOut() string
	// GeneratePluginConfigs returns the plugin configurations. This will always be
	// non-empty in v1beta1 and v1.
	GeneratePluginConfigs() []GeneratePluginConfig
	// GenerateManagedConfig returns the managed mode configuration.
	// This may will never be nil.
	GenerateManagedConfig() GenerateManagedConfig
	// GenerateTypeConfig returns the types to generate code for. This overrides other type
	// filters from input configurations, which exist in v2.
	// This will always be nil in v2
	GenerateTypeConfig() GenerateTypeConfig

	isGenerateConfig()
}

// NewGenerateConfig returns a validated GenerateConfig.
func NewGenerateConfig(
	cleanPluginOuts bool,
	generatePluginConfigs []GeneratePluginConfig,
	generateManagedConfig GenerateManagedConfig,
	generateTypeConfig GenerateTypeConfig,
	options ...GenerateConfigOption,
) (GenerateConfig, error) {
	generateConfigOptions := newGenerateConfigOptions()
	for _, option := range options {
		option(generateConfigOptions)
	}
	if err := validateFileDescriptorSetOut(generateConfigOptions.fileDescriptorSetOut); err != nil {
		return nil, err
	}
	if len(generatePluginConfigs) == 0 && generateConfigOptions.fileDescriptorSetOut == "" {
		return nil, newNoPluginsError()
	}
	return &generateConfig{
		cleanPluginOuts:       cleanPluginOuts,
		fileDescriptorSetOut:  generateConfigOptions.fileDescriptorSetOut,
		generatePluginConfigs: generatePluginConfigs,
		generateManagedConfig: generateManagedConfig,
		generateTypeConfig:    generateTypeConfig,
	}, nil
}

// GenerateConfigOption is an option for a new GenerateConfig.
type GenerateConfigOption func(*generateConfigOptions)

// WithFileDescriptorSetOut returns a new GenerateConfigOption that sets the output file path
// for the FileDescriptorSet.
func WithFileDescriptorSetOut(fileDescriptorSetOut string) GenerateConfigOption {
	return func(generateConfigOptions *generateConfigOptions) {
		generateConfigOptions.fileDescriptorSetOut = fileDescriptorSetOut
	}
}

// *** PRIVATE ***

type generateConfig struct {
	cleanPluginOuts       bool
	fileDescriptorSetOut  string
	generatePluginConfigs []GeneratePluginConfig
	generateManagedConfig GenerateManagedConfig
	generateTypeConfig    GenerateTypeConfig
}

type generateConfigOptions struct {
	fileDescriptorSetOut string
}

func newGenerateConfigOptions() *generateConfigOptions {
	return &generateConfigOptions{}
}

func newGenerateConfigFromExternalFileV1Beta1(
	externalFile externalBufGenYAMLFileV1Beta1,
) (GenerateConfig, error) {
	generateManagedConfig, err := newGenerateManagedConfigFromExternalV1Beta1(externalFile.Managed, externalFile.Options)
	if err != nil {
		return nil, err
	}
	if len(externalFile.Plugins) == 0 {
		return nil, newNoPluginsError()
	}
	generatePluginConfigs, err := xslices.MapError(
		externalFile.Plugins,
		newGeneratePluginConfigFromExternalV1Beta1,
	)
	if err != nil {
		return nil, err
	}
	return &generateConfig{
		generatePluginConfigs: generatePluginConfigs,
		generateManagedConfig: generateManagedConfig,
	}, nil
}

func newGenerateConfigFromExternalFileV1(
	externalFile externalBufGenYAMLFileV1,
) (GenerateConfig, error) {
	generateManagedConfig, err := newGenerateManagedConfigFromExternalV1(externalFile.Managed)
	if err != nil {
		return nil, err
	}
	if len(externalFile.Plugins) == 0 {
		return nil, newNoPluginsError()
	}
	generatePluginConfigs, err := xslices.MapError(
		externalFile.Plugins,
		newGeneratePluginConfigFromExternalV1,
	)
	if err != nil {
		return nil, err
	}
	return &generateConfig{
		generatePluginConfigs: generatePluginConfigs,
		generateManagedConfig: generateManagedConfig,
		generateTypeConfig:    newGenerateTypeConfig(externalFile.Types.Include),
	}, nil
}

func newGenerateConfigFromExternalFileV2(
	externalFile externalBufGenYAMLFileV2,
) (GenerateConfig, error) {
	if err := validateFileDescriptorSetOut(externalFile.FileDescriptorSetOut); err != nil {
		return nil, err
	}
	generateManagedConfig, err := newGenerateManagedConfigFromExternalV2(externalFile.Managed)
	if err != nil {
		return nil, err
	}
	generatePluginConfigs, err := xslices.MapError(
		externalFile.Plugins,
		newGeneratePluginConfigFromExternalV2,
	)
	if err != nil {
		return nil, err
	}
	return &generateConfig{
		cleanPluginOuts:       externalFile.Clean,
		fileDescriptorSetOut:  externalFile.FileDescriptorSetOut,
		generateManagedConfig: generateManagedConfig,
		generatePluginConfigs: generatePluginConfigs,
	}, nil
}

func (g *generateConfig) CleanPluginOuts() bool {
	return g.cleanPluginOuts
}

func (g *generateConfig) FileDescriptorSetOut() string {
	return g.fileDescriptorSetOut
}

func (g *generateConfig) GeneratePluginConfigs() []GeneratePluginConfig {
	return g.generatePluginConfigs
}

func (g *generateConfig) GenerateManagedConfig() GenerateManagedConfig {
	return g.generateManagedConfig
}

func (g *generateConfig) GenerateTypeConfig() GenerateTypeConfig {
	return g.generateTypeConfig
}

func (*generateConfig) isGenerateConfig() {}

func validateFileDescriptorSetOut(fileDescriptorSetOut string) error {
	if fileDescriptorSetOut == "" {
		return nil
	}
	if strings.TrimSpace(fileDescriptorSetOut) == "" {
		return fmt.Errorf("invalid file_descriptor_set_out %q: must be a file path", fileDescriptorSetOut)
	}
	if strings.HasSuffix(fileDescriptorSetOut, "/") || strings.HasSuffix(fileDescriptorSetOut, "\\") {
		return fmt.Errorf("invalid file_descriptor_set_out %q: must be a file path, not a directory", fileDescriptorSetOut)
	}
	cleanPath := path.Clean(strings.ReplaceAll(fileDescriptorSetOut, "\\", "/"))
	baseName := path.Base(cleanPath)
	if cleanPath == "." ||
		cleanPath == ".." ||
		cleanPath == "/" ||
		baseName == "." ||
		baseName == ".." ||
		baseName == "/" ||
		strings.HasSuffix(cleanPath, ":") {
		return fmt.Errorf("invalid file_descriptor_set_out %q: must be a file path, not a directory", fileDescriptorSetOut)
	}
	return nil
}

func newNoPluginsError() error {
	return errors.New("must specify at least one plugin")
}
