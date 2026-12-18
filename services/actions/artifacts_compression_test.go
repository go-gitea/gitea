// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	"gitea.dev/modules/zstd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestLocalStorage(t testing.TB) storage.ObjectStorage {
	t.Helper()
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{
		Type: setting.LocalStorageType,
		Path: t.TempDir(),
	})
	require.NoError(t, err)
	return st
}

func TestCompressArtifactIfBeneficial(t *testing.T) {
	ctx := t.Context()

	t.Run("disabled policy leaves object untouched", func(t *testing.T) {
		st := newTestLocalStorage(t)
		payload := []byte(strings.Repeat("compressible-artifact-line\n", 500))
		_, err := st.Save("1/1/orig.chunk", bytes.NewReader(payload), int64(len(payload)))
		require.NoError(t, err)

		art := &actions_model.ActionArtifact{
			ID:                 1,
			StoragePath:        "1/1/orig.chunk",
			FileSize:           int64(len(payload)),
			FileCompressedSize: int64(len(payload)),
		}
		res, err := CompressArtifactIfBeneficial(ctx, st, art, setting.ArtifactCompressionNone)
		require.NoError(t, err)
		assert.False(t, res.Compressed)
	})

	t.Run("compressible payload compressed with balanced and maximum and seekable", func(t *testing.T) {
		for _, policy := range []setting.ArtifactCompressionPolicy{
			setting.ArtifactCompressionBalanced,
			setting.ArtifactCompressionMaximum,
		} {
			t.Run(string(policy), func(t *testing.T) {
				st := newTestLocalStorage(t)
				payload := []byte(strings.Repeat("0123456789abcdef-log-artifact-data\n", 8000))
				origHash := sha256.Sum256(payload)
				origPath := "1/2/test.chunk"
				_, err := st.Save(origPath, bytes.NewReader(payload), int64(len(payload)))
				require.NoError(t, err)

				art := &actions_model.ActionArtifact{
					ID:                    2,
					StoragePath:           origPath,
					FileSize:              int64(len(payload)),
					FileCompressedSize:    int64(len(payload)),
					ContentEncodingOrType: actions_model.ContentTypeZip,
				}
				res, err := CompressArtifactIfBeneficial(ctx, st, art, policy)
				require.NoError(t, err)
				require.True(t, res.Compressed)
				assert.Equal(t, origPath, res.OldPath)
				assert.True(t, strings.HasPrefix(res.NewPath, origPath+"."))
				assert.True(t, strings.HasSuffix(res.NewPath, ".zst"))
				assert.Equal(t, actions_model.StorageEncodingZstdSeekable, res.Encoding)
				assert.Less(t, res.StoredSize, art.FileSize)

				art.StoragePath = res.NewPath
				art.FileCompressedSize = res.StoredSize
				art.StorageEncoding = res.Encoding

				// Compressed objects must never be served via direct URLs.
				_, err = GetArtifactV4ServeDirectURL(art, http.MethodGet)
				assert.ErrorIs(t, err, storage.ErrURLNotSupported)

				// Transparent reader must decode exact bytes and support random Seek().
				r, err := OpenArtifactReader(st, art)
				require.NoError(t, err)
				defer r.Close()

				decoded, err := io.ReadAll(r)
				require.NoError(t, err)
				assert.Equal(t, origHash, sha256.Sum256(decoded))

				// Seek to middle and read slice.
				off := int64(len(payload) / 2)
				pos, err := r.Seek(off, io.SeekStart)
				require.NoError(t, err)
				assert.Equal(t, off, pos)
				sliceBuf := make([]byte, 128)
				_, err = io.ReadFull(r, sliceBuf)
				require.NoError(t, err)
				assert.Equal(t, payload[off:off+128], sliceBuf)
			})
		}
	})

	t.Run("incompressible payload keeps original", func(t *testing.T) {
		st := newTestLocalStorage(t)
		payload := make([]byte, 64*1024)
		_, err := rand.Read(payload)
		require.NoError(t, err)

		origPath := "1/3/random.chunk"
		_, err = st.Save(origPath, bytes.NewReader(payload), int64(len(payload)))
		require.NoError(t, err)

		art := &actions_model.ActionArtifact{
			ID:                    3,
			StoragePath:           origPath,
			FileSize:              int64(len(payload)),
			FileCompressedSize:    int64(len(payload)),
			ContentEncodingOrType: actions_model.ContentTypeZip,
		}
		res, err := CompressArtifactIfBeneficial(ctx, st, art, setting.ArtifactCompressionBalanced)
		require.NoError(t, err)
		assert.False(t, res.Compressed)
	})

	t.Run("legacy v3 gzip is skipped", func(t *testing.T) {
		st := newTestLocalStorage(t)
		payload := []byte(strings.Repeat("a", 4096))
		_, err := st.Save("1/4/legacy.chunk.gz", bytes.NewReader(payload), int64(len(payload)))
		require.NoError(t, err)

		art := &actions_model.ActionArtifact{
			ID:                    4,
			StoragePath:           "1/4/legacy.chunk.gz",
			FileSize:              int64(len(payload)),
			FileCompressedSize:    int64(len(payload)),
			ContentEncodingOrType: actions_model.ContentEncodingV3Gzip,
		}
		res, err := CompressArtifactIfBeneficial(ctx, st, art, setting.ArtifactCompressionMaximum)
		require.NoError(t, err)
		assert.False(t, res.Compressed)
	})
}

func BenchmarkArtifactCompression(b *testing.B) {
	ctx := b.Context()
	textData := []byte(strings.Repeat("INFO 2026-12-08 worker=4 status=ok duration=12ms\n", 10000))
	binaryLike := bytes.Repeat([]byte{0x00, 0x01, 0x7f, 0x45, 0x4c, 0x46, 0x02, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}, 32768)
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.Create("random.bin")
	require.NoError(b, err)
	rnd := make([]byte, 256*1024)
	_, err = rand.Read(rnd)
	require.NoError(b, err)
	_, err = fw.Write(rnd)
	require.NoError(b, err)
	require.NoError(b, zw.Close())
	incompressibleZip := zipBuf.Bytes()

	cases := []struct {
		name    string
		payload []byte
		policy  setting.ArtifactCompressionPolicy
	}{
		{"text_balanced", textData, setting.ArtifactCompressionBalanced},
		{"text_maximum", textData, setting.ArtifactCompressionMaximum},
		{"binary_balanced", binaryLike, setting.ArtifactCompressionBalanced},
		{"existing_zip_balanced", incompressibleZip, setting.ArtifactCompressionBalanced},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			st := newTestLocalStorage(b)
			origPath := "bench/orig.chunk"
			_, err := st.Save(origPath, bytes.NewReader(tc.payload), int64(len(tc.payload)))
			require.NoError(b, err)
			b.SetBytes(int64(len(tc.payload)))
			for b.Loop() {
				art := &actions_model.ActionArtifact{
					ID:                    100,
					StoragePath:           origPath,
					FileSize:              int64(len(tc.payload)),
					FileCompressedSize:    int64(len(tc.payload)),
					ContentEncodingOrType: actions_model.ContentTypeZip,
				}
				res, err := CompressArtifactIfBeneficial(ctx, st, art, tc.policy)
				if err != nil {
					b.Fatal(err)
				}
				if res.Compressed {
					_ = st.Delete(res.NewPath)
				}
			}
		})
	}
}

type corruptArtifactStorage struct {
	storage.ObjectStorage
	candidate string
}

func (s *corruptArtifactStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	if strings.HasSuffix(path, ".zst") {
		s.candidate = path
		return s.ObjectStorage.Save(path, bytes.NewReader(make([]byte, size)), size)
	}
	return s.ObjectStorage.Save(path, r, size)
}

func TestArtifactCompressionResourceLimitsAndVerification(t *testing.T) {
	st := newTestLocalStorage(t)
	payload := bytes.Repeat([]byte("test artifact line\n"), 10000)
	path := "test/original.chunk"
	_, err := st.Save(path, bytes.NewReader(payload), int64(len(payload)))
	require.NoError(t, err)
	art := &actions_model.ActionArtifact{StoragePath: path, FileSize: int64(len(payload)), FileCompressedSize: int64(len(payload))}
	old := setting.Actions.ArtifactStorageCompressionMaxSize
	defer func() { setting.Actions.ArtifactStorageCompressionMaxSize = old }()
	setting.Actions.ArtifactStorageCompressionMaxSize = int64(len(payload) - 1)
	res, err := CompressArtifactIfBeneficial(t.Context(), st, art, setting.ArtifactCompressionMaximum)
	require.NoError(t, err)
	require.False(t, res.Compressed)
	setting.Actions.ArtifactStorageCompressionMaxSize = int64(len(payload) + 1)
	require.True(t, tryAcquireArtifactCompressionSlot())
	res, err = CompressArtifactIfBeneficial(t.Context(), st, art, setting.ArtifactCompressionMaximum)
	artifactCompressionActive.Add(-1)
	require.NoError(t, err)
	require.False(t, res.Compressed)
	corrupt := &corruptArtifactStorage{ObjectStorage: st}
	_, err = CompressArtifactIfBeneficial(t.Context(), corrupt, art, setting.ArtifactCompressionMaximum)
	require.Error(t, err)
	require.NotEmpty(t, corrupt.candidate)
	_, err = st.Stat(corrupt.candidate)
	require.Error(t, err)
	original, err := st.Open(path)
	require.NoError(t, err)
	defer original.Close()
	data, err := io.ReadAll(original)
	require.NoError(t, err)
	require.Equal(t, payload, data)
	res, err = CompressArtifactIfBeneficial(t.Context(), st, art, setting.ArtifactCompressionMaximum)
	require.NoError(t, err)
	require.True(t, res.Compressed)
	_, err = st.Stat(path)
	require.NoError(t, err)
}

type cancelAfterRead struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r cancelAfterRead) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.cancel()
	return n, err
}

type cancelAfterSaveStorage struct {
	storage.ObjectStorage
	cancel    context.CancelFunc
	candidate string
}

func (s *cancelAfterSaveStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	n, err := s.ObjectStorage.Save(path, r, size)
	s.candidate = path
	s.cancel()
	return n, err
}

func TestArtifactCompressionCancellation(t *testing.T) {
	st := newTestLocalStorage(t)
	data := bytes.Repeat([]byte("compress cancellation data\n"), 70000)
	const path = "original"
	_, err := st.Save(path, bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	art := &actions_model.ActionArtifact{StoragePath: path, FileSize: int64(len(data)), FileCompressedSize: int64(len(data))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = CompressArtifactFromReader(ctx, st, art, setting.ArtifactCompressionMaximum, func() (io.ReadCloser, error) {
		return cancelAfterRead{io.NopCloser(bytes.NewReader(data)), cancel}, nil
	}, "")
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, artifactCompressionActive.Load())
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	wrapped := &cancelAfterSaveStorage{ObjectStorage: st, cancel: cancel2}
	_, err = CompressArtifactIfBeneficial(ctx2, wrapped, art, setting.ArtifactCompressionMaximum)
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, wrapped.candidate)
	_, err = st.Stat(wrapped.candidate)
	require.Error(t, err)
	_, err = st.Stat(path)
	require.NoError(t, err)
	require.Zero(t, artifactCompressionActive.Load())
}

func TestArtifactCompressionConcurrency(t *testing.T) {
	for _, limit := range []int{1, 2, 4} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompressionConcurrency, limit)()
			st := newTestLocalStorage(t)
			data := bytes.Repeat([]byte("parallel compression data\n"), 20000)
			started := make(chan struct{}, limit)
			release := make(chan struct{})
			var wg sync.WaitGroup
			type outcome struct {
				result *CompressArtifactResult
				err    error
			}
			results := make(chan outcome, limit)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for i := range limit {
				wg.Go(func() {
					art := &actions_model.ActionArtifact{StoragePath: fmt.Sprintf("source-%d", i), FileSize: int64(len(data))}
					res, err := CompressArtifactFromReader(ctx, st, art, setting.ArtifactCompressionBalanced, func() (io.ReadCloser, error) {
						started <- struct{}{}
						select {
						case <-release:
							return io.NopCloser(bytes.NewReader(data)), nil
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}, "")
					results <- outcome{res, err}
				})
			}
			defer func() { cancel(); wg.Wait() }()
			for range limit {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("compression slots not acquired")
				}
			}
			require.Equal(t, int32(limit), artifactCompressionActive.Load())
			res, err := CompressArtifactFromReader(ctx, st, &actions_model.ActionArtifact{StoragePath: "overflow", FileSize: int64(len(data))}, setting.ArtifactCompressionBalanced, func() (io.ReadCloser, error) {
				t.Error("saturated job must not open source")
				return nil, io.ErrUnexpectedEOF
			}, "")
			require.NoError(t, err)
			require.False(t, res.Compressed)
			close(release)
			wg.Wait()
			for range limit {
				out := <-results
				require.NoError(t, out.err)
				require.True(t, out.result.Compressed)
			}
			require.Zero(t, artifactCompressionActive.Load())
		})
	}
}

func TestArtifactMaximumLowerMemoryCompatibility(t *testing.T) {
	randomBlock := make([]byte, artifactMaximumBlockSize/2)
	rng := mathrand.New(mathrand.NewPCG(123, 456))
	for i := range randomBlock {
		randomBlock[i] = byte(rng.Uint32())
	}
	// Uniform byte frequencies do not imply incompressibility: long-distance
	// repeats must still benefit from maximum-effort encoding.
	payloads := [][]byte{bytes.Repeat(randomBlock, 4), bytes.Repeat([]byte("source file and workflow log line\n"), 40000), append(append([]byte{}, randomBlock...), bytes.Repeat([]byte("compressible"), 100000)...)}
	opts, err := artifactCompressionWriterOptions(setting.ArtifactCompressionMaximum)
	require.NoError(t, err)
	for _, payload := range payloads {
		encode := func(opts []zstd.WriterOption) []byte {
			var buf bytes.Buffer
			w, err := zstd.NewSeekableWriter(&buf, artifactMaximumBlockSize, opts...)
			require.NoError(t, err)
			_, err = w.Write(payload)
			require.NoError(t, err)
			require.NoError(t, w.Close())
			return buf.Bytes()
		}
		old := encode([]zstd.WriterOption{zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(4 * 1024 * 1024)})
		actual := encode(opts)
		require.Equal(t, old, actual)
		r, err := zstd.NewSeekableReader(bytes.NewReader(actual), zstd.WithDecoderConcurrency(1))
		require.NoError(t, err)
		offset := int64(artifactMaximumBlockSize - 128)
		_, err = r.Seek(offset, io.SeekStart)
		require.NoError(t, err)
		got := make([]byte, 256)
		_, err = io.ReadFull(r, got)
		require.NoError(t, err)
		require.Equal(t, payload[offset:offset+256], got)
		require.NoError(t, r.Close())
	}
}
