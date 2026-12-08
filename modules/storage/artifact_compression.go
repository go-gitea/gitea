// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package storage

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/zstd"
)

const (
	artifactCompressionSuffix    = ".zst"
	artifactCompressionBlockSize = 1024 * 1024
)

var (
	artifactCompressionSlot          = make(chan struct{}, 1)
	errArtifactCompressionNotSmaller = errors.New("compressed artifact would exceed size limit")
)

// IsCompressedArtifact reports whether the server stored an additional compression layer.
func IsCompressedArtifact(path string) bool {
	return strings.HasSuffix(path, artifactCompressionSuffix)
}

type artifactLogicalInfo struct {
	os.FileInfo
	size int64
}

func (i artifactLogicalInfo) Size() int64 { return i.size }

type compressedArtifactObject struct {
	*zstd.SeekableReader
	info os.FileInfo
}

func (o *compressedArtifactObject) Stat() (os.FileInfo, error) { return o.info, nil }

// OpenArtifact exposes original uploaded bytes, regardless of the current write policy.
func OpenArtifact(st ObjectStorage, path string) (Object, error) {
	obj, err := st.Open(path)
	if err != nil || !IsCompressedArtifact(path) {
		return obj, err
	}
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, err
	}
	reader, err := zstd.NewSeekableReader(obj, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(artifactCompressionBlockSize))
	if err != nil {
		_ = obj.Close()
		return nil, err
	}
	size, err := reader.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = reader.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	return &compressedArtifactObject{reader, artifactLogicalInfo{info, size}}, nil
}

type artifactCompressionWriter struct {
	w         io.Writer
	remaining int64
}

func (w *artifactCompressionWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errArtifactCompressionNotSmaller
	}
	n, err := w.w.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// CompressArtifact is best-effort and only accepts a freshly stored, unpublished object.
// The returned path must be used when publishing the artifact metadata.
func CompressArtifact(st ObjectStorage, path string, size int64) string {
	mode := setting.Actions.ArtifactStorageCompression
	if mode == "" || mode == "none" || size < 64*1024 || size > setting.Actions.ArtifactStorageCompressionMaxSize {
		return path
	}
	select {
	case artifactCompressionSlot <- struct{}{}:
		defer func() { <-artifactCompressionSlot }()
	default:
		return path
	}
	compressed, err := compressArtifact(st, path, size, mode == "maximum")
	if err != nil {
		if !errors.Is(err, errArtifactCompressionNotSmaller) {
			log.Warn("Artifact storage compression: %v", err)
		}
		return path
	}
	return compressed
}

func compressArtifact(st ObjectStorage, path string, size int64, maximum bool) (string, error) {
	// A 1% saving is required to justify a second storage encoding and read overhead.
	limit := size - size/100
	tmp, err := os.CreateTemp("", "gitea-artifact-compress-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	originalHash, err := encodeArtifact(st, path, size, maximum, &artifactCompressionWriter{tmp, limit})
	if err != nil {
		return "", err
	}
	encodedInfo, err := tmp.Stat()
	if err != nil {
		return "", err
	}
	encodedSize := encodedInfo.Size()
	compressedPath := path + artifactCompressionSuffix
	written, err := st.Save(compressedPath, io.NewSectionReader(tmp, 0, encodedSize), encodedSize)
	if err == nil && written == encodedSize {
		err = verifyCompressedArtifact(st, compressedPath, size, originalHash)
	} else if err == nil {
		err = fmt.Errorf("wrote %d of %d bytes", written, encodedSize)
	}
	if err != nil {
		if cleanupErr := st.Delete(compressedPath); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
			log.Warn("Delete failed compressed artifact: %v", cleanupErr)
		}
		return "", fmt.Errorf("save compressed artifact: %w", err)
	}
	if err := st.Delete(path); err != nil {
		log.Warn("Delete original artifact after compression: %v", err)
	}
	return compressedPath, nil
}

func verifyCompressedArtifact(st ObjectStorage, path string, size int64, expectedHash []byte) error {
	obj, err := OpenArtifact(st, path)
	if err != nil {
		return err
	}
	defer obj.Close()
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(obj, size+1))
	if err != nil {
		return err
	}
	if n != size || !bytes.Equal(expectedHash, digest.Sum(nil)) {
		return errors.New("artifact compression round-trip mismatch")
	}
	return nil
}

func encodeArtifact(st ObjectStorage, path string, size int64, maximum bool, dest io.Writer) ([]byte, error) {
	obj, err := st.Open(path)
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	level := zstd.SpeedDefault
	if maximum {
		level = zstd.SpeedBestCompression
	}
	writer, err := zstd.NewSeekableWriter(dest, artifactCompressionBlockSize, zstd.WithEncoderLevel(level), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(artifactCompressionBlockSize), zstd.WithLowerEncoderMem(true))
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	n, err := io.Copy(writer, io.TeeReader(io.LimitReader(obj, size+1), digest))
	closeErr := writer.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	if n != size {
		return nil, fmt.Errorf("artifact length changed: %d != %d", n, size)
	}
	return digest.Sum(nil), nil
}
