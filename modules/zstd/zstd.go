// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Package zstd provides a high-level API for reading and writing zstd-compressed data.
// It supports both regular and seekable zstd streams.
// It's not a new wheel, but a wrapper around the zstd and zstd-seekable-format-go packages.
package zstd

import (
	"errors"
	"io"

	seekable "github.com/SaveTheRbtz/zstd-seekable-format-go/pkg"
	"github.com/klauspost/compress/zstd"
)

type Writer zstd.Encoder

var _ io.WriteCloser = (*Writer)(nil)

// NewWriter returns a new zstd writer.
func NewWriter(w io.Writer, opts ...WriterOption) (*Writer, error) {
	zstdW, err := zstd.NewWriter(w, opts...)
	if err != nil {
		return nil, err
	}
	return (*Writer)(zstdW), nil
}

func (w *Writer) Write(p []byte) (int, error) {
	return (*zstd.Encoder)(w).Write(p)
}

func (w *Writer) Close() error {
	return (*zstd.Encoder)(w).Close()
}

type Reader zstd.Decoder

var _ io.ReadCloser = (*Reader)(nil)

const defaultMaxWindowSize = 128 * 1024 * 1024 // the zstd CLI's default, bounds the history buffer an untrusted frame can request

// NewReader returns a new zstd reader.
func NewReader(r io.Reader, opts ...ReaderOption) (*Reader, error) {
	zstdR, err := zstd.NewReader(r, append([]ReaderOption{zstd.WithDecoderMaxWindow(defaultMaxWindowSize)}, opts...)...)
	if err != nil {
		return nil, err
	}
	return (*Reader)(zstdR), nil
}

func (r *Reader) Read(p []byte) (int, error) {
	return (*zstd.Decoder)(r).Read(p)
}

func (r *Reader) Close() error {
	(*zstd.Decoder)(r).Close() // no error returned
	return nil
}

type SeekableWriter struct {
	buf      []byte
	n        int
	w        *seekable.Writer
	encoder  *zstd.Encoder
	writeErr error
	closeErr error
}

var _ io.WriteCloser = (*SeekableWriter)(nil)

// NewSeekableWriter returns a zstd writer to compress data to seekable format.
// blockSize is an important parameter, it should be decided according to the actual business requirements.
// If it's too small, the compression ratio could be very bad, even no compression at all.
// If it's too large, it could cost more traffic when reading the data partially from underlying storage.
func NewSeekableWriter(w io.Writer, blockSize int, opts ...WriterOption) (*SeekableWriter, error) {
	if blockSize <= 0 {
		return nil, errors.New("seekable zstd block size must be positive")
	}
	zstdW, err := zstd.NewWriter(nil, opts...)
	if err != nil {
		return nil, err
	}

	seekableW, err := seekable.NewWriter(w, zstdW)
	if err != nil {
		_ = zstdW.Close()
		return nil, err
	}

	return &SeekableWriter{
		buf:     make([]byte, blockSize),
		w:       seekableW,
		encoder: zstdW,
	}, nil
}

func (w *SeekableWriter) Write(p []byte) (int, error) {
	if w.w == nil {
		return 0, io.ErrClosedPipe
	}
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	written := 0
	for len(p) > 0 {
		n := copy(w.buf[w.n:], p)
		w.n += n
		written += n
		p = p[n:]

		if w.n == len(w.buf) {
			if _, err := w.w.Write(w.buf); err != nil {
				w.writeErr = err
				return written, err
			}
			w.n = 0
		}
	}
	return written, nil
}

func (w *SeekableWriter) Close() error {
	if w.w == nil {
		return w.closeErr
	}
	if w.writeErr == nil && w.n > 0 {
		_, w.writeErr = w.w.Write(w.buf[:w.n])
	}
	w.closeErr = errors.Join(w.writeErr, w.w.Close(), w.encoder.Close())
	w.w = nil
	w.encoder = nil
	w.buf = nil
	w.n = 0
	return w.closeErr
}

type SeekableReader struct {
	r        *seekable.Reader
	decoder  *zstd.Decoder
	c        func() error
	closeErr error
}

var _ io.ReadSeekCloser = (*SeekableReader)(nil)

// NewSeekableReader returns a zstd reader to decompress data from seekable format.
func NewSeekableReader(r io.ReadSeeker, opts ...ReaderOption) (*SeekableReader, error) {
	zstdR, err := zstd.NewReader(nil, opts...)
	if err != nil {
		return nil, err
	}

	seekableR, err := seekable.NewReader(r, zstdR)
	if err != nil {
		zstdR.Close()
		return nil, err
	}

	ret := &SeekableReader{
		r:       seekableR,
		decoder: zstdR,
	}
	if closer, ok := r.(io.Closer); ok {
		ret.c = closer.Close
	}

	return ret, nil
}

func (r *SeekableReader) Read(p []byte) (int, error) {
	if r.r == nil {
		return 0, io.ErrClosedPipe
	}
	return r.r.Read(p)
}

func (r *SeekableReader) Seek(offset int64, whence int) (int64, error) {
	if r.r == nil {
		return 0, io.ErrClosedPipe
	}
	return r.r.Seek(offset, whence)
}

func (r *SeekableReader) Close() error {
	if r.r == nil {
		return r.closeErr
	}
	r.closeErr = r.r.Close()
	r.decoder.Close()
	if r.c != nil {
		r.closeErr = errors.Join(r.closeErr, r.c())
	}
	r.r = nil
	r.decoder = nil
	r.c = nil
	return r.closeErr
}
