// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"uuid"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/zstd"
)

const (
	artifactBalancedBlockSize = 512 * 1024
	artifactMaximumBlockSize  = 1024 * 1024
	minArtifactCompressSize   = 512 // skip tiny objects where seekable frame overhead exceeds savings
)

var (
	artifactCompressionActive atomic.Int32
	errCompressedNotSmaller   = errors.New("compressed artifact does not achieve meaningful size reduction")
)

// Never wait for a compression slot: overloaded uploads retain their original representation.
func tryAcquireArtifactCompressionSlot() bool {
	limit := int32(setting.Actions.ArtifactStorageCompressionConcurrency)
	for {
		active := artifactCompressionActive.Load()
		if active >= limit {
			return false
		}
		if artifactCompressionActive.CompareAndSwap(active, active+1) {
			return true
		}
	}
}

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
			zstd.WithWindowSize(1024 * 1024), // 1 MiB
		}, nil
	case setting.ArtifactCompressionMaximum:
		return []zstd.WriterOption{
			zstd.WithEncoderLevel(zstd.SpeedBestCompression),
			zstd.WithEncoderConcurrency(1),
			zstd.WithLowerEncoderMem(true),
			zstd.WithWindowSize(4 * 1024 * 1024), // 4 MiB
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
	zr, err := zstd.NewSeekableReader(obj, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(4*1024*1024))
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
// It verifies the stored compressed stream before publication and never mutates the original object in place.
// The caller is responsible for updating the database row and then deleting OldPath (or deleting NewPath if DB update fails).
func CompressArtifactIfBeneficial(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, policy setting.ArtifactCompressionPolicy) (*CompressArtifactResult, error) {
	if art == nil {
		return &CompressArtifactResult{}, nil
	}
	return CompressArtifactFromReader(ctx, st, art, policy, func() (io.ReadCloser, error) { return st.Open(art.StoragePath) }, "")
}

// artifactContextReader observes cancellation between bounded reads. The storage
// interface does not expose request contexts, so a blocked backend read may still
// need to complete before cancellation can be observed.
type artifactContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r artifactContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return n, ctxErr
	}
	return n, err
}

// VerifyArtifactUpload checks the original storage object when compression was skipped.
func VerifyArtifactUpload(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, checksum string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if checksum == "" {
		info, err := st.Stat(art.StoragePath)
		if err != nil {
			return err
		}
		if info.Size() != art.FileSize {
			return errors.New("artifact upload size mismatch")
		}
		return ctx.Err()
	}
	obj, err := st.Open(art.StoragePath)
	if err != nil {
		return err
	}
	defer obj.Close()
	h := sha256.New()
	n, err := io.Copy(h, artifactContextReader{ctx, io.LimitReader(obj, art.FileSize+1)})
	if err != nil {
		return err
	}
	if n != art.FileSize || checksum != "sha256:"+hex.EncodeToString(h.Sum(nil)) {
		return errors.New("artifact upload size or checksum mismatch")
	}
	return ctx.Err()
}

// CopyVerifiedArtifact snapshots an uploaded object to a private destination.
// The source remains available until the caller publishes the new pointer.
func CopyVerifiedArtifact(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, destination, checksum string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if destination == art.StoragePath || destination == "" || art.FileSize < 0 || art.FileSize == math.MaxInt64 {
		return errors.New("invalid artifact snapshot destination or size")
	}
	src, err := st.Open(art.StoragePath)
	if err != nil {
		return err
	}
	h := sha256.New()
	written, err := st.Save(destination, artifactContextReader{ctx, io.TeeReader(io.LimitReader(src, art.FileSize+1), h)}, art.FileSize)
	err = errors.Join(err, src.Close())
	if err == nil && written != art.FileSize {
		err = errors.New("artifact snapshot size mismatch")
	}
	actualChecksum := "sha256:" + hex.EncodeToString(h.Sum(nil))
	if err == nil && checksum != "" && checksum != actualChecksum {
		err = errors.New("artifact upload checksum mismatch")
	}
	if err == nil {
		candidate := *art
		candidate.StoragePath = destination
		err = VerifyArtifactUpload(ctx, st, &candidate, actualChecksum)
	}
	if err != nil {
		_ = st.Delete(destination)
	}
	return err
}

// CompressArtifactFromReader builds a candidate directly from an immutable upload stream.
// open must return a fresh reader; the caller retains the source until publication.
func CompressArtifactFromReader(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, policy setting.ArtifactCompressionPolicy, open func() (io.ReadCloser, error), checksum string) (*CompressArtifactResult, error) {
	if !policy.IsEnabled() || art == nil || art.StoragePath == "" || art.IsZstdSeekable() {
		return &CompressArtifactResult{}, nil
	}
	if art.ContentEncodingOrType == actions_model.ContentEncodingV3Gzip {
		return &CompressArtifactResult{}, nil
	}
	if art.FileSize < minArtifactCompressSize || art.FileSize > setting.Actions.ArtifactStorageCompressionMaxSize {
		return &CompressArtifactResult{}, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !tryAcquireArtifactCompressionSlot() {
		return &CompressArtifactResult{}, nil
	}
	defer artifactCompressionActive.Add(-1)

	opts, err := artifactCompressionWriterOptions(policy)
	if err != nil {
		return nil, err
	}

	src, err := open()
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
	blockSize := artifactBalancedBlockSize
	if policy == setting.ArtifactCompressionMaximum {
		blockSize = artifactMaximumBlockSize
	}
	zw, err := zstd.NewSeekableWriter(counter, blockSize, opts...)
	if err != nil {
		return nil, fmt.Errorf("zstd.NewSeekableWriter: %w", err)
	}

	origHasher := sha256.New()
	copiedLen, copyErr := io.Copy(zw, io.TeeReader(artifactContextReader{ctx, io.LimitReader(src, art.FileSize+1)}, origHasher))
	closeErr := zw.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if copyErr != nil || closeErr != nil {
		combined := errors.Join(copyErr, closeErr)
		if errors.Is(combined, errCompressedNotSmaller) {
			return &CompressArtifactResult{}, nil
		}
		return nil, fmt.Errorf("compress artifact %d: %w", art.ID, combined)
	}

	if copiedLen != art.FileSize {
		return nil, fmt.Errorf("artifact size changed: read %d, expected %d", copiedLen, art.FileSize)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if checksum != "" && checksum != "sha256:"+hex.EncodeToString(origHasher.Sum(nil)) {
		return nil, errors.New("artifact upload checksum mismatch")
	}
	compressedSize := counter.written
	if !meaningfulCompressionSavings(copiedLen, compressedSize) {
		return &CompressArtifactResult{}, nil
	}

	newPath := strings.TrimSuffix(art.StoragePath, ".zst") + "." + uuid.New().String() + ".zst"
	written, err := st.Save(newPath, artifactContextReader{ctx, io.NewSectionReader(tmpFile, 0, compressedSize)}, compressedSize)
	if err != nil {
		_ = st.Delete(newPath)
		return nil, fmt.Errorf("save compressed artifact %q: %w", newPath, err)
	}
	if written != compressedSize {
		_ = st.Delete(newPath)
		return nil, fmt.Errorf("compressed artifact size mismatch: wrote %d, expected %d", written, compressedSize)
	}

	if err := verifyStoredArtifact(ctx, st, newPath, copiedLen, origHasher.Sum(nil)); err != nil {
		_ = st.Delete(newPath)
		return nil, fmt.Errorf("verify stored compressed artifact %q: %w", newPath, err)
	}

	if err := ctx.Err(); err != nil {
		_ = st.Delete(newPath)
		return nil, err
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

func verifyStoredArtifact(ctx context.Context, st storage.ObjectStorage, path string, size int64, expectedHash []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reader, err := OpenArtifactReader(st, &actions_model.ActionArtifact{StoragePath: path, StorageEncoding: actions_model.StorageEncodingZstdSeekable})
	if err != nil {
		return err
	}
	defer reader.Close()
	digest := sha256.New()
	n, err := io.Copy(digest, artifactContextReader{ctx, io.LimitReader(reader, size+1)})
	if err != nil {
		return err
	}
	if n != size || !bytes.Equal(expectedHash, digest.Sum(nil)) {
		return errors.New("compressed artifact round-trip mismatch")
	}
	return nil
}
