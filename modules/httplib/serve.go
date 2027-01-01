// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package httplib

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	charsetModule "gitea.dev/modules/charset"
	"gitea.dev/modules/container"
	"gitea.dev/modules/httpcache"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/typesniffer"
	"gitea.dev/modules/util"

	"github.com/klauspost/compress/gzhttp"
)

type ServeHeaderOptions struct {
	ContentType   string // defaults to "application/octet-stream"
	ContentLength *int64

	Filename           string
	ContentDisposition ContentDispositionType

	ContentSecurityPolicy string // defaults to serveHeaderCspUserContent, not used for PDF, audio and video

	CacheIsPublic bool
	CacheDuration time.Duration // defaults to 5 minutes
	LastModified  time.Time
}

const (
	// Disable JS execution on the same origin, since we serve the file from the same origin as Gitea server.
	// "style-src" is for SVG inline styles (from Display SVG files as images instead of text #14101)
	serveHeaderCspUserContent = "default-src 'none'; style-src 'unsafe-inline'; sandbox"

	// No sandbox attribute for PDF as it breaks rendering in at least Safari.
	// This should generally be safe as scripts inside PDF can not escape the PDF document.
	// See https://bugs.chromium.org/p/chromium/issues/detail?id=413851 for more discussion.
	// HINT: PDF-RENDER-SANDBOX: PDF won't render in sandboxed context
	serveHeaderCspPdf = "default-src 'none'; style-src 'unsafe-inline'"

	// For audios and videos, actually it doesn't really need CSP (just like Gitea <= 1.25)
	serveHeaderCspAudioVideo = ""
)

func serveSetHeaderContentRelated(w http.ResponseWriter, opts ServeHeaderOptions) {
	header := w.Header()
	contentType := util.IfZero(opts.ContentType, typesniffer.MimeTypeApplicationOctetStream)
	header.Set("Content-Type", contentType)
	header.Set("X-Content-Type-Options", "nosniff")

	csp := util.IfZero(opts.ContentSecurityPolicy, serveHeaderCspUserContent)
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil { // browsers may parse malformed types differently
		if mediaType == "application/pdf" {
			csp = serveHeaderCspPdf
		}
		if strings.HasPrefix(mediaType, "video/") || strings.HasPrefix(mediaType, "audio/") {
			csp = serveHeaderCspAudioVideo
		}
	}
	if csp != "" {
		header.Set("Content-Security-Policy", csp)
	} else {
		header.Del("Content-Security-Policy")
	}
}

// ServeSetHeaders sets necessary content serve headers
func ServeSetHeaders(w http.ResponseWriter, opts ServeHeaderOptions) {
	header := w.Header()

	skipCompressionExts := container.SetOf(".gz", ".bz2", ".zip", ".xz", ".zst", ".deb", ".apk", ".jar", ".avif", ".png", ".jpeg", ".jpg", ".jxl", ".webp")
	if skipCompressionExts.Contains(strings.ToLower(path.Ext(opts.Filename))) {
		w.Header().Add(gzhttp.HeaderNoCompression, "1")
	}

	serveSetHeaderContentRelated(w, opts)

	if opts.ContentLength != nil {
		header.Set("Content-Length", strconv.FormatInt(*opts.ContentLength, 10))
	}
	if opts.Filename != "" {
		contentDisposition := util.IfZero(opts.ContentDisposition, ContentDispositionAttachment)
		header.Set("Content-Disposition", encodeContentDisposition(contentDisposition, path.Base(opts.Filename)))
		header.Set("Access-Control-Expose-Headers", "Content-Disposition")
	}

	httpcache.SetCacheControlInHeader(header, &httpcache.CacheControlOptions{
		IsPublic: opts.CacheIsPublic,
		MaxAge:   opts.CacheDuration,
	})

	if !opts.LastModified.IsZero() {
		// http.TimeFormat required a UTC time, refer to https://pkg.go.dev/net/http#TimeFormat
		header.Set("Last-Modified", opts.LastModified.UTC().Format(http.TimeFormat))
	}
}

func serveSetHeadersByUserContent(w http.ResponseWriter, contentPrefetchBuf []byte, opts ServeHeaderOptions) {
	var detectCharset bool

	if opts.ContentType == "" && setting.MimeTypeMap.Enabled {
		fileExtension := strings.ToLower(path.Ext(opts.Filename))
		opts.ContentType = setting.MimeTypeMap.Map[fileExtension]
		detectCharset = strings.HasPrefix(opts.ContentType, "text/") && !strings.Contains(opts.ContentType, "charset=")
	}

	if opts.ContentType == "" {
		sniffedType := typesniffer.DetectContentType(contentPrefetchBuf)
		if sniffedType.IsBrowsableBinaryType() {
			opts.ContentType = sniffedType.GetMimeType()
		} else if sniffedType.IsText() {
			//  intentionally do not render user's HTML content as a page, for safety, and avoid content spamming & abusing
			opts.ContentType = "text/plain"
			detectCharset = true
		} else {
			opts.ContentType = typesniffer.MimeTypeApplicationOctetStream
		}
	}

	if detectCharset {
		if charset, _ := charsetModule.DetectEncoding(contentPrefetchBuf); charset != "" {
			opts.ContentType += "; charset=" + strings.ToLower(charset)
		}
	}

	if opts.ContentDisposition == "" {
		sniffedType := typesniffer.FromContentType(opts.ContentType)
		opts.ContentDisposition = ContentDispositionInline
		if sniffedType.IsSvgImage() && !setting.UI.SVG.Enabled {
			opts.ContentDisposition = ContentDispositionAttachment
		}
	}

	ServeSetHeaders(w, opts)
}

const mimeDetectionBufferLen = 1024

// EvaluateRange applies RFC 9110 Range and If-Range rules, setting the range headers
func EvaluateRange(r *http.Request, w http.ResponseWriter, size int64) (start, length int64, status int) {
	if size > 0 {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	unit, spec, _ := strings.Cut(r.Header.Get("Range"), "=")
	firstPos, lastPos, isRange := strings.Cut(spec, "-")
	if r.Method != http.MethodGet || size <= 0 || !strings.EqualFold(unit, "bytes") || !isRange {
		return 0, size, http.StatusOK
	}
	ifRange := r.Header.Get("If-Range")
	if ifRange != "" && ifRange != w.Header().Get(util.Iif(strings.HasPrefix(ifRange, `"`), "ETag", "Last-Modified")) {
		return 0, size, http.StatusOK
	}

	first, firstErr := strconv.ParseUint(firstPos, 10, 63)
	last, lastErr := strconv.ParseUint(lastPos, 10, 63)
	end := size - 1
	switch {
	case firstPos == "" && lastErr == nil:
		start = max(size-int64(last), 0)
	case firstErr == nil && lastPos == "":
		start = int64(first)
	case firstErr == nil && lastErr == nil && last >= first:
		start, end = int64(first), min(int64(last), end)
	default:
		return 0, size, http.StatusOK
	}
	if start >= size {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		return 0, size, http.StatusRequestedRangeNotSatisfiable
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	return start, end - start + 1, http.StatusPartialContent
}

func ServeUserContentByReader(r *http.Request, w http.ResponseWriter, size int64, reader io.Reader, opts ServeHeaderOptions) {
	if opts.ContentLength != nil {
		panic("do not set ContentLength, use size argument instead")
	}
	buf := make([]byte, mimeDetectionBufferLen)
	n, err := util.ReadAtMost(reader, buf)
	if err != nil {
		http.Error(w, "serve content: unable to pre-read", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if n >= 0 {
		buf = buf[:n]
	}
	serveSetHeadersByUserContent(w, buf, opts)

	// if no size or no supported range, serve as 200 (complete response)
	start, partialLength, status := EvaluateRange(r, w, size)
	if status == http.StatusOK {
		if size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, io.MultiReader(bytes.NewReader(buf), reader)) // just like http.ServeContent, not necessary to handle the error
		}
		return
	}
	if status == http.StatusRequestedRangeNotSatisfiable {
		http.Error(w, http.StatusText(status), status)
		return
	}

	// do our best to support the minimal "Range" request (no support for multiple range: "Range: bytes=0-50, 100-150")
	//
	// GET /...
	// Range: bytes=0-1023
	//
	// HTTP/1.1 206 Partial Content
	// Content-Range: bytes 0-1023/146515
	// Content-Length: 1024

	w.Header().Set("Content-Length", strconv.FormatInt(partialLength, 10))

	if seeker, ok := reader.(io.Seeker); ok && start > int64(len(buf)) { // a seek reopens S3 and Azure streams
		if _, err = seeker.Seek(start, io.SeekStart); err != nil {
			http.Error(w, "serve content: unable to seek", http.StatusInternalServerError)
			return
		}
	} else {
		reader = io.MultiReader(bytes.NewReader(buf), reader) // reset the reader to the beginning
		if _, err = io.CopyN(io.Discard, reader, start); err != nil {
			http.Error(w, "serve content: unable to skip", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusPartialContent)
	_, _ = io.CopyN(w, reader, partialLength) // just like http.ServeContent, not necessary to handle the error
}

func ServeUserContentByFile(r *http.Request, w http.ResponseWriter, file fs.File, opts ServeHeaderOptions) {
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "unable to serve file, stat error", http.StatusInternalServerError)
		return
	}
	opts.LastModified = info.ModTime()
	ServeUserContentByReader(r, w, info.Size(), file, opts)
}
