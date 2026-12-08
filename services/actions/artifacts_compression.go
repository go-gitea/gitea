// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/zstd"
)

const (
	artifactZstdBlockSize   = 128 * 1024 // 128 KiB seekable frames
	minArtifactCompressSize = 512        // skip tiny objects where seekable frame overhead exceeds savings
)

var (
	artifactCompressionSemaphore = make(chan struct{}, min(4, max(1, runtime.GOMAXPROCS(0))))
	errCompressedNotSmaller      = errors.New("compressed artifact does not achieve meaningful size reduction")
)

type limitedWriteCounter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (l *limitedWriteCounter) Write(p []byte) (int, error) {
	if l.written+int64(len(p)) > l.limit {
		return 0, errCompressedNotSmaller
	}
	n, err := l.w.Write(p)
	l.written += int64(n)
	return n, err
}

func acquireArtifactCompressionSlot(ctx context.Context) (func(), error) {
	select {
	case artifactCompressionSemaphore <- struct{}{}:
		return func() { <-artifactCompressionSemaphore }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func meaningfulCompressionSavings(originalSize, compressedSize int64) bool {
	if originalSize < minArtifactCompressSize || compressedSize <= 0 || compressedSize >= originalSize {
		return false
	}
	minSavings := max(int64(64), originalSize/20) // require at least 5% (and >= 64B) reduction
	return originalSize-compressedSize >= minSavings
}

func artifactCompressionWriterOptions(policy setting.ArtifactCompressionPolicy) ([]zstd.WriterOption, error) {
	switch policy {
	case setting.ArtifactCompressionBalanced:
		return []zstd.WriterOption{
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(1 << 20), // 1 MiB
		}, nil
	case setting.ArtifactCompressionMaximum:
		return []zstd.WriterOption{
			zstd.WithEncoderLevel(zstd.SpeedBestCompression),
			zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(4 << 20), // 4 MiB
		}, nil
	default:
		return nil, fmt.Errorf("unsupported artifact compression policy: %q", policy)
	}
}

// OpenArtifactReader opens an artifact from storage, transparently decoding seekable Zstandard if compressed at rest.
func OpenArtifactReader(st storage.ObjectStorage, art *actions_model.ActionArtifact) (io.ReadSeekCloser, error) {
	obj, err := st.Open(art.StoragePath)
	if err != nil {
		return nil, err
	}
	if !art.IsZstdSeekable() {
		return obj, nil
	}
	zr, err := zstd.NewSeekableReader(obj)
	if err != nil {
		_ = obj.Close()
		return nil, fmt.Errorf("zstd.NewSeekableReader %q: %w", art.StoragePath, err)
	}
	return zr, nil
}

// CompressArtifactResult describes a newly written compressed object that has not yet replaced the DB pointer.
type CompressArtifactResult struct {
	Compressed bool
	OldPath    string
	NewPath    string
	StoredSize int64
	Encoding   string
}

// CompressArtifactIfBeneficial attempts to compress a finalized artifact using seekable Zstandard.
// It verifies the compressed stream before saving it to a new storage path and never mutates the original object in place.
// The caller is responsible for updating the database row and then deleting OldPath (or deleting NewPath if DB update fails).
func CompressArtifactIfBeneficial(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, policy setting.ArtifactCompressionPolicy) (*CompressArtifactResult, error) {
	if !policy.IsEnabled() || art == nil || art.StoragePath == "" || art.IsZstdSeekable() {
		return &CompressArtifactResult{}, nil
	}
	if art.ContentEncodingOrType == actions_model.ContentEncodingV3Gzip {
		return &CompressArtifactResult{}, nil
	}
	if art.FileSize < minArtifactCompressSize {
		return &CompressArtifactResult{}, nil
	}

	release, err := acquireArtifactCompressionSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	opts, err := artifactCompressionWriterOptions(policy)
	if err != nil {
		return nil, err
	}

	src, err := st.Open(art.StoragePath)
	if err != nil {
		return nil, fmt.Errorf("open artifact %q: %w", art.StoragePath, err)
	}
	defer src.Close()

	tmpFile, err := os.CreateTemp("", "gitea-artifact-zstd-*")
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
	}()

	maxAllowedSize := art.FileSize - max(int64(64), art.FileSize/20)
	counter := &limitedWriteCounter{w: tmpFile, limit: maxAllowedSize}
	zw, err := zstd.NewSeekableWriter(counter, artifactZstdBlockSize, opts...)
	if err != nil {
		return nil, fmt.Errorf("zstd.NewSeekableWriter: %w", err)
	}

	origHasher := sha256.New()
	copiedLen, copyErr := io.Copy(zw, io.TeeReader(src, origHasher))
	closeErr := zw.Close()
	if copyErr != nil || closeErr != nil {
		combined := errors.Join(copyErr, closeErr)
		if errors.Is(combined, errCompressedNotSmaller) {
			return &CompressArtifactResult{}, nil
		}
		return nil, fmt.Errorf("compress artifact %d: %w", art.ID, combined)
	}

	compressedSize := counter.written
	if !meaningfulCompressionSavings(copiedLen, compressedSize) {
		return &CompressArtifactResult{}, nil
	}

	// Verify the seekable Zstandard stream and its seek table before publishing.
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek temp file for verify: %w", err)
	}
	zr, err := zstd.NewSeekableReader(tmpFile)
	if err != nil {
		return nil, fmt.Errorf("verify seekable zstd header: %w", err)
	}
	verifyHasher := sha256.New()
	decodedLen, verifyErr := io.Copy(verifyHasher, zr)
	_ = zr.Close()
	if verifyErr != nil {
		return nil, fmt.Errorf("verify seekable zstd stream: %w", verifyErr)
	}
	if decodedLen != copiedLen || hex.EncodeToString(verifyHasher.Sum(nil)) != hex.EncodeToString(origHasher.Sum(nil)) {
		return nil, fmt.Errorf("verify seekable zstd mismatch: decoded %d vs %d", decodedLen, copiedLen)
	}

	// Re-open or seek temp file for upload (zr.Close does not close tmpFile because SeekableReader only closes if Closer, wait: *os.File IS io.Closer!)
	// Note: zstd.NewSeekableReader(tmpFile) sets r.c = tmpFile.Close, so zr.Close() closed tmpFile. Re-open tmpName for upload.
	uploadFile, err := os.Open(tmpName)
	if err != nil {
		return nil, fmt.Errorf("reopen verified temp file: %w", err)
	}
	defer uploadFile.Close()

	newPath := strings.TrimSuffix(art.StoragePath, ".zst") + ".zst"
	if newPath == art.StoragePath {
		newPath = art.StoragePath + ".zst"
	}
	written, err := st.Save(newPath, uploadFile, compressedSize)
	if err != nil {
		_ = st.Delete(newPath)
		return nil, fmt.Errorf("save compressed artifact %q: %w", newPath, err)
	}
	if written != compressedSize {
		_ = st.Delete(newPath)
		return nil, fmt.Errorf("compressed artifact size mismatch: wrote %d, expected %d", written, compressedSize)
	}

	log.Debug("Compressed artifact %d (%s): %d -> %d bytes", art.ID, policy, copiedLen, compressedSize)
	return &CompressArtifactResult{
		Compressed: true,
		OldPath:    art.StoragePath,
		NewPath:    newPath,
		StoredSize: compressedSize,
		Encoding:   actions_model.StorageEncodingZstdSeekable,
	}, nil
}
