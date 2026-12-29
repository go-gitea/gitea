// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

var _ ObjectStorage = &LocalStorage{}

// LocalStorage represents a local files storage
type LocalStorage struct {
	ctx context.Context
	dir string
}

// NewLocalStorage returns a local files
func NewLocalStorage(ctx context.Context, config *setting.Storage) (ObjectStorage, error) {
	// prepare storage root path
	if !filepath.IsAbs(config.Path) {
		return nil, fmt.Errorf("LocalStorage config.Path should have been prepared by setting/storage.go and should be an absolute path, but not: %q", config.Path)
	}
	storageRoot := util.FilePathJoinAbs(config.Path)

	// create the storage root if not exist
	log.Info("Creating new Local Storage at %s", storageRoot)
	if err := os.MkdirAll(storageRoot, os.ModePerm); err != nil {
		return nil, err
	}

	return &LocalStorage{
		ctx: ctx,
		dir: storageRoot,
	}, nil
}

// localStorageTempDir is the directory for unfinished uploads, it is inside the storage root because "rename" needs the same filesystem
const localStorageTempDir = "tmp"

// openRoot opens the storage root. All files must be accessed by it, then neither a path nor a symlink can lead to a file outside.
// It is opened for each operation because the directory might be replaced when Gitea is running, for example: by a new mount.
func (l *LocalStorage) openRoot() (*os.Root, error) {
	return os.OpenRoot(l.dir)
}

// buildLocalPath returns the path relative to the storage root, or "." for the storage root itself
func (l *LocalStorage) buildLocalPath(p string) string {
	return util.IfZero(util.PathJoinRelX(p), ".")
}

// Open a file
func (l *LocalStorage) Open(path string) (Object, error) {
	root, err := l.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(l.buildLocalPath(path))
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (l *LocalStorage) createTemp(root *os.Root) (*os.File, string, error) {
	if err := root.MkdirAll(localStorageTempDir, os.ModePerm); err != nil {
		return nil, "", err
	}
	name := localStorageTempDir + "/upload-" + util.CryptoRandomString(16)
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666) // it follows the umask
	return f, name, err
}

// Save a file
func (l *LocalStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	root, err := l.openRoot()
	if err != nil {
		return 0, err
	}
	defer root.Close()

	p := l.buildLocalPath(path)
	if err := root.MkdirAll(pathpkg.Dir(p), os.ModePerm); err != nil {
		return 0, err
	}

	// Create a temporary file to save to
	tmp, tmpName, err := l.createTemp(root)
	if err != nil {
		return 0, err
	}
	tmpRemoved := false
	defer func() {
		if !tmpRemoved {
			_ = tmp.Close()
			_ = util.RootRemoveWithRetry(root, tmpName)
		}
	}()

	n, err := io.Copy(tmp, r)
	if err != nil {
		return 0, err
	}

	if err := tmp.Close(); err != nil {
		return 0, err
	}

	if err := util.RootRenameWithRetry(root, tmpName, p); err != nil {
		return 0, err
	}

	tmpRemoved = true

	return n, nil
}

// Stat returns the info of the file
func (l *LocalStorage) Stat(path string) (os.FileInfo, error) {
	root, err := l.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Stat(l.buildLocalPath(path))
}

func (l *LocalStorage) deleteEmptyParentDirs(root *os.Root, localPath string) {
	for parent := pathpkg.Dir(localPath); parent != "."; parent = pathpkg.Dir(parent) {
		if err := root.Remove(parent); err != nil && !os.IsNotExist(err) {
			// since the target file has been deleted, parent dir error is not related to the file deletion itself.
			break
		}
	}
}

// Delete deletes the file in storage and removes the empty parent directories (if possible)
func (l *LocalStorage) Delete(path string) error {
	root, err := l.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	localPath := l.buildLocalPath(path)
	err = util.RootRemoveWithRetry(root, localPath)
	l.deleteEmptyParentDirs(root, localPath)
	return err
}

func (l *LocalStorage) ServeDirectURL(path, name, _ string, reqParams *ServeDirectOptions) (*url.URL, error) {
	return nil, ErrURLNotSupported
}

func (l *LocalStorage) normalizeWalkError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		// ignore it because the file may be deleted during the walk, and we don't care about it
		return nil
	}
	return err
}

// IterateObjects iterates across the objects in the local storage
func (l *LocalStorage) IterateObjects(dirName string, fn func(path string, obj Object) error) error {
	root, err := l.openRoot()
	if err != nil {
		return l.normalizeWalkError(err)
	}
	defer root.Close()

	return fs.WalkDir(root.FS(), l.buildLocalPath(dirName), func(path string, d fs.DirEntry, errWalk error) error {
		if err := l.ctx.Err(); err != nil {
			return err
		}
		if errWalk != nil {
			return l.normalizeWalkError(errWalk)
		}
		if d.IsDir() {
			return nil
		}

		obj, err := root.Open(path)
		if err != nil {
			return l.normalizeWalkError(err)
		}
		defer obj.Close()
		return fn(path, obj)
	})
}

func init() {
	RegisterStorageType(setting.LocalStorageType, NewLocalStorage)
}
