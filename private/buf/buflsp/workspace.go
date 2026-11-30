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

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"maps"
	"slices"

	"buf.build/go/standard/xlog/xslog"
	"buf.build/go/standard/xslices"
	"github.com/bufbuild/buf/private/buf/bufctl"
	"github.com/bufbuild/buf/private/buf/bufworkspace"
	"github.com/bufbuild/buf/private/bufpkg/bufcheck"
	"github.com/bufbuild/buf/private/bufpkg/bufmodule"
	"github.com/bufbuild/buf/private/pkg/normalpath"
	"github.com/bufbuild/buf/private/pkg/storage"
	"github.com/bufbuild/protocompile/experimental/incremental"
	"github.com/bufbuild/protocompile/experimental/ir"
	"github.com/bufbuild/protocompile/experimental/report"
	"go.lsp.dev/uri"
)

// errUnresolvableWorkspace is an unsupported workspace error.
type errUnresolvableWorkspace uri.URI

func (e errUnresolvableWorkspace) Error() string {
	return fmt.Sprintf("unresolvable workspace for %q", string(e))
}

// workspaceManager tracks all workspaces the LSP is currently handling, per file.
type workspaceManager struct {
	lsp        *lsp
	workspaces []*workspace
}

// newWorkspaceManager creates a new workspace manager.
func newWorkspaceManager(lsp *lsp) *workspaceManager {
	return &workspaceManager{lsp: lsp}
}

// LeaseWorkspace attempts to find and lease the workspace for the given URI string. If the
// workspace has not been seen before, a new workspace is created. This may fail.
func (w *workspaceManager) LeaseWorkspace(ctx context.Context, fileURI uri.URI) (*workspace, error) {
	defer func() {
		// Run a cleanup as a lazy job.
		w.Cleanup(ctx)
		w.lsp.logger.Debug("workspace: lease workspace", slog.Int("active", len(w.workspaces)))
	}()

	workspace, err := w.getOrCreateWorkspace(ctx, fileURI)
	if err != nil {
		return nil, err
	}
	workspace.Lease()
	return workspace, nil
}

// Cleanup removes any workspaces no longer referenced.
func (w *workspaceManager) Cleanup(ctx context.Context) {
	// Delete in-place.
	index := 0
	for _, workspace := range w.workspaces {
		if workspace.refCount > 0 || workspace.hasOpenFile() {
			w.workspaces[index] = workspace
			index++
			continue // workspace in use
		}
		w.lsp.logger.Debug("workspace: cleanup removing workspace", slog.String("parent", workspace.workspaceURI.FsPath()))
		for _, file := range workspace.pathToFile {
			file.Close(ctx)
		}
		workspace.pathToFile = nil
	}
	for j := index; j < len(w.workspaces); j++ {
		w.workspaces[j] = nil
	}
	w.workspaces = w.workspaces[:index]
}

// RemoveFile handles a file deleted on disk.
func (w *workspaceManager) RemoveFile(ctx context.Context, file *file) {
	file.clearEditorState(ctx)
	for _, workspace := range w.workspaces {
		if !slices.Contains(slices.Collect(maps.Values(workspace.pathToFile)), file) {
			continue
		}
		if err := workspace.Refresh(ctx); err != nil {
			w.lsp.logger.Error(
				"could not refresh workspace",
				slog.String("uri", string(file.uri)),
				xslog.ErrorAttr(err),
			)
			continue
		}
		for _, workspaceFile := range workspace.pathToFile {
			if workspaceFile.IsOpenInEditor() {
				workspaceFile.Refresh(ctx)
			}
		}
	}
}

// createWorkspace creates a new workspace for the protocol URI.
func (w *workspaceManager) getOrCreateWorkspace(ctx context.Context, fileURI uri.URI) (*workspace, error) {
	// This looks for a workspace that already has ownership over the URI.
	// If a new file is added we will create a new workspace.
	// Reusing workspaces is an optimization. Matching is on best-effort.
	fileName := fileURI.FsPath()
	for _, workspace := range w.workspaces {
		if _, ok := workspace.fileNameToFileInfo[fileName]; ok {
			// Workspace already exists for this file. Refresh to update.
			if err := workspace.Refresh(ctx); err != nil {
				return nil, err
			}
			w.lsp.logger.Debug("workspace: reusing workspace", slog.String("file", fileURI.FsPath()), slog.String("parent", workspace.workspaceURI.FsPath()))
			return workspace, nil
		}
	}

	// Workspaces are unresolvable for cached files.
	isCache := normalpath.ContainsPath(w.lsp.container.CacheDirPath(), fileName, normalpath.Absolute)
	if isCache {
		w.lsp.logger.Debug("workspace: unresolvable cache file outside workspace", slog.String("path", fileName))
		return nil, errUnresolvableWorkspace(fileURI)
	}
	// Add the workspace to the manager.
	workspace := &workspace{
		lsp:          w.lsp,
		workspaceURI: fileURI,
	}
	if err := workspace.Refresh(ctx); err != nil {
		return nil, err
	}
	w.workspaces = append(w.workspaces, workspace)
	return workspace, nil
}

// workspace is a workspace referenced from an open file by the client.
type workspace struct {
	lsp *lsp

	// refCount counts all the files that currently reference this workspace.
	// A refCount of zero will be removed by the workspaceManager on cleanup.
	refCount           int
	workspaceURI       uri.URI // File that created this workspace.
	workspace          bufworkspace.Workspace
	fileNameToFileInfo map[string]bufmodule.FileInfo
	pathToFile         map[string]*file
	checkClient        bufcheck.Client
}

// Lease increments the reference count.
func (w *workspace) Lease() {
	w.lsp.logger.Debug("workspace: lease", slog.String("path", w.workspaceURI.FsPath()))
	w.refCount++
}

// Release decrements the reference count.
func (w *workspace) Release() {
	w.lsp.logger.Debug("workspace: release", slog.String("path", w.workspaceURI.FsPath()))
	if w.refCount <= 0 {
		w.lsp.logger.Error("workspace: refcount released below zero", slog.String("path", w.workspaceURI.FsPath()))
		return
	}
	w.refCount--
}

// hasOpenFile reports whether any file in this workspace is open in the editor.
func (w *workspace) hasOpenFile() bool {
	for _, file := range w.pathToFile {
		if file.IsOpenInEditor() {
			return true
		}
	}
	return false
}

// Refresh rebuilds the workspace and required context.
func (w *workspace) Refresh(ctx context.Context) error {
	if w == nil {
		return nil
	}
	fileName := w.workspaceURI.FsPath()
	bufWorkspace, err := w.getBufWorkspace(ctx, fileName)
	if err != nil {
		w.lsp.logger.Error("workspace: get workspace", slog.String("file", fileName), xslog.ErrorAttr(err))
		return err
	}
	fileNameToFileInfo := make(map[string]bufmodule.FileInfo)
	for _, module := range bufWorkspace.Modules() {
		if err := module.WalkFileInfos(ctx, func(fileInfo bufmodule.FileInfo) error {
			if fileInfo.FileType() != bufmodule.FileTypeProto {
				return nil
			}
			fileNameToFileInfo[fileInfo.LocalPath()] = fileInfo
			return nil
		}); err != nil {
			return err
		}
	}
	// Get the check client for the workspace.
	checkClient, err := w.lsp.controller.GetCheckClientForWorkspace(ctx, bufWorkspace, w.lsp.wasmRuntime)
	if err != nil {
		w.lsp.logger.Warn("workspace: get check client", slog.String("file", fileName), xslog.ErrorAttr(err))
	}

	// Update the workspace.
	w.workspace = bufWorkspace
	w.fileNameToFileInfo = fileNameToFileInfo
	w.checkClient = checkClient
	w.indexFiles(ctx)

	var newFiles []*file
	for _, file := range w.pathToFile {
		if file.ir == nil {
			newFiles = append(newFiles, file)
		}
	}
	if len(newFiles) == 0 {
		return nil
	}
	if _, err := w.compile(ctx, newFiles); err != nil {
		w.lsp.logger.Error("workspace: compile new files", slog.String("file", fileName), xslog.ErrorAttr(err))
		return nil
	}
	for _, file := range newFiles {
		file.IndexSymbols(ctx)
	}
	return nil
}

// compile compiles files and sets their IR.
func (w *workspace) compile(ctx context.Context, files []*file) (*report.Report, error) {
	var evictQueryKeys []any
	openerMap := w.lsp.opener.Get()
	for path, file := range w.pathToFile {
		current := openerMap[path]
		if current == nil || current.Text() != file.file.Text() {
			openerMap[path] = file.file
			if current != nil {
				evictQueryKeys = append(evictQueryKeys, file.queryFileKeys()...)
			}
		}
	}

	for path := range openerMap {
		if _, ok := w.pathToFile[path]; !ok {
			delete(openerMap, path)
		}
	}
	w.lsp.queryExecutor.Evict(evictQueryKeys...)

	queries := xslices.Map(files, func(file *file) incremental.Query[*ir.File] {
		return file.queryIR()
	})
	results, diagnosticReport, err := incremental.Run(ctx, w.lsp.queryExecutor, queries...)
	if err != nil {
		return nil, err
	}
	for i, file := range files {
		file.ir = results[i].Value
		file.celTypesEnv = nil
	}
	return diagnosticReport, nil
}

// getBufWorkspace resolves the buf Workspace for the file.
//
// Without a config override, the workspace is discovered by walking up from
// the file to the controlling buf.yaml or buf.work.yaml. With a config
// override, the workspace is resolved from the client's root folder containing
// the file, so module paths in the override are relative to that folder.
func (w *workspace) getBufWorkspace(ctx context.Context, fileName string) (bufworkspace.Workspace, error) {
	if w.lsp.configOverride == "" {
		return w.lsp.controller.GetWorkspace(ctx, fileName)
	}
	rootDirPath, err := w.lsp.rootDirPathForFile(fileName)
	if err != nil {
		return nil, err
	}
	return w.lsp.controller.GetWorkspace(
		ctx,
		rootDirPath,
		bufctl.WithConfigOverride(w.lsp.configOverride),
	)
}

// FileInfo returns an iterator over the files in the workspace.
func (w *workspace) FileInfo() iter.Seq[bufmodule.FileInfo] {
	return func(yield func(bufmodule.FileInfo) bool) {
		if w == nil {
			return
		}
		for _, fileInfo := range w.fileNameToFileInfo {
			if !yield(fileInfo) {
				return
			}
		}
	}
}

// Workspace returns the buf Workspace.
func (w *workspace) Workspace() bufworkspace.Workspace {
	if w == nil {
		return nil
	}
	return w.workspace
}

// GetModule resolves the Module for the protocol URI.
func (w *workspace) GetModule(fileURI uri.URI) bufmodule.Module {
	if w == nil {
		return nil
	}
	fileName := fileURI.FsPath()
	if fileInfo, ok := w.fileNameToFileInfo[fileName]; ok {
		return fileInfo.Module()
	}
	w.lsp.logger.Warn("workspace: module not found", slog.String("file", fileName), slog.String("parent", w.workspaceURI.FsPath()))
	return nil
}

// CheckClient returns the buf check Client configured for the workspace.
func (w *workspace) CheckClient() bufcheck.Client {
	if w == nil {
		return nil
	}
	return w.checkClient
}

// PathToFile is an index of all files within the workspace.
func (w *workspace) PathToFile() map[string]*file {
	if w == nil {
		return nil
	}
	return w.pathToFile
}

// indexFiles builds the pathToFile mapping.
func (w *workspace) indexFiles(ctx context.Context) {
	w.lsp.logger.Debug("workspace: index files", slog.String("path", w.workspaceURI.FsPath()))
	previous := w.pathToFile
	w.pathToFile = make(map[string]*file, len(previous))

	for fileInfo := range w.fileInfos(ctx) {
		file, ok := previous[fileInfo.Path()]
		if !ok {
			fileURI := FilePathToURI(fileInfo.LocalPath())
			file = w.lsp.fileManager.Track(fileURI)
			w.lsp.logger.Debug("workspace: index track file", slog.String("path", file.uri.FsPath()))
		}

		// Currently we only associate a file with one workspace. This assumption isn't accurate
		// for shared dependencies. Here we update to the latest, most recently used, workspace.
		// This will make goto definition and find references only work in that workspace.
		if oldWorkspace := file.workspace; oldWorkspace != nil && oldWorkspace != w {
			oldWorkspace.Release()
			w.Lease()
			file.workspace = w
		}

		file.objectInfo = fileInfo
		if err := file.ReadFromWorkspace(ctx); err != nil {
			w.lsp.logger.Error(
				"failed to read contents for file",
				xslog.ErrorAttr(err),
				slog.String("file", fileInfo.Path()),
			)
		}

		// Update index.
		w.pathToFile[fileInfo.Path()] = file
		delete(previous, fileInfo.Path())
	}
	// Drop all unused files. It was deleted from the workspace.
	for _, file := range previous {
		w.lsp.logger.Debug("workspace: index drop file", slog.String("path", file.uri.FsPath()))
		file.Close(ctx)
	}
}

// fileInfos returns all files within the workspace.
//
// This consists of files within the workspace plus WKTs.
func (w *workspace) fileInfos(ctx context.Context) iter.Seq[storage.ObjectInfo] {
	return func(yield func(storage.ObjectInfo) bool) {
		seen := make(map[string]struct{})
		for fileInfo := range w.FileInfo() {
			if !yield(fileInfo) {
				return
			}
			seen[fileInfo.Path()] = struct{}{}
		}
		// Add all wellknown types if not provided within the workspace.
		if err := w.lsp.wktBucket.Walk(ctx, "", func(objectInfo storage.ObjectInfo) error {
			if _, ok := seen[objectInfo.Path()]; !ok {
				if !yield(wktObjectInfo{objectInfo}) {
					return io.EOF
				}
			}
			return nil
		}); err != nil && !errors.Is(err, io.EOF) {
			w.lsp.logger.Error("wkt bucket failed", xslog.ErrorAttr(err))
		}
	}
}
