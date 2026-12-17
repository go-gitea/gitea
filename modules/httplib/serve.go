// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package httplib

import (
	"bytes"
	"errors"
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

	CacheIsPublic bool
	CacheDuration time.Duration // defaults to 5 minutes
	LastModified  time.Time
}

const (
	// Disable JS execution on the same origin, since we serve the file from the same origin as Gitea server.
	// 'unsafe-inline' is needed by inline script and SVG inline styles (from Display SVG files as images instead of text #14101),
	// So we don't set any "*-src" rule here, just use sandbox.
	serveHeaderCspDefault = "sandbox allow-scripts allow-modals allow-popups allow-downloads"

	// No sandbox attribute for PDF as it breaks rendering in at least Safari.
	// This should generally be safe as scripts inside PDF can not escape the PDF document.
	// See https://bugs.chromium.org/p/chromium/issues/detail?id=413851 for more discussion.
	// HINT: PDF-RENDER-SANDBOX: PDF won't render in sandboxed context
	serveHeaderCspPdf = "default-src 'none'; style-src 'unsafe-inline'"

	// For audios and videos, actually it doesn't really need CSP (just like Gitea <= 1.25)
	serveHeaderCspAudioVideo = ""
)

func serveSetHeaderContentRelated(w http.ResponseWriter, contentType string) {
	header := w.Header()
	contentType = util.IfZero(contentType, typesniffer.MimeTypeApplicationOctetStream)
	header.Set("Content-Type", contentType)
	header.Set("X-Content-Type-Options", "nosniff")

	csp := serveHeaderCspDefault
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

	serveSetHeaderContentRelated(w, opts.ContentType)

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

	if setting.MimeTypeMap.Enabled {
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

// ifRangeMatches reports whether an If-Range validator matches the response about to be served (RFC 9110 13.1.5):
// a strong entity tag equal to its ETag, or an HTTP date equal to its Last-Modified time. Otherwise the client holds
// bytes of another revision, and the range must not be combined with them.
func ifRangeMatches(ifRange string, header http.Header) bool {
	if strings.HasPrefix(ifRange, `"`) {
		etag := header.Get("ETag")
		return etag != "" && ifRange == etag
	}
	if strings.HasPrefix(ifRange, "W/") {
		return false
	}
	ifRangeTime, err := http.ParseTime(ifRange)
	if err != nil {
		return false
	}
	lastModified, err := http.ParseTime(header.Get("Last-Modified"))
	return err == nil && ifRangeTime.Equal(lastModified)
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

	// content reads from the beginning again; a range response seeks the original reader instead when it can
	content := io.MultiReader(bytes.NewReader(buf), reader)

	rangeHeader := r.Header.Get("Range")

	// if no size, no supported range, or an If-Range validator that no longer matches, serve as 200 (complete response)
	ifRange := r.Header.Get("If-Range")
	if size <= 0 || !strings.HasPrefix(rangeHeader, "bytes=") || (ifRange != "" && !ifRangeMatches(ifRange, w.Header())) {
		if size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		_, _ = io.Copy(w, content) // just like http.ServeContent, not necessary to handle the error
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

	_, rangeParts, _ := strings.Cut(rangeHeader, "=")
	rangeBytesStart, rangeBytesEnd, found := strings.Cut(rangeParts, "-")
	if rangeBytesStart == "" && found {
		// suffix range "bytes=-N" requests the last N bytes, or the whole content if it is shorter
		suffixLength, err := strconv.ParseInt(rangeBytesEnd, 10, 64)
		if err != nil || suffixLength <= 0 {
			http.Error(w, "invalid suffix range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		rangeBytesStart, rangeBytesEnd = strconv.FormatInt(max(size-suffixLength, 0), 10), ""
	}
	start, err := strconv.ParseInt(rangeBytesStart, 10, 64)
	if start < 0 || start >= size {
		err = errors.New("invalid start range")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
		return
	}
	end, err := strconv.ParseInt(rangeBytesEnd, 10, 64)
	if rangeBytesEnd == "" && found {
		err = nil
		end = size - 1
	}
	if end >= size {
		end = size - 1
	}
	if end < start {
		err = errors.New("invalid end range")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	partialLength := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	w.Header().Set("Content-Length", strconv.FormatInt(partialLength, 10))

	if seeker, ok := reader.(io.Seeker); ok {
		if _, err = seeker.Seek(start, io.SeekStart); err != nil {
			http.Error(w, "serve content: unable to seek", http.StatusInternalServerError)
			return
		}
		content = reader
	} else {
		if _, err = io.CopyN(io.Discard, content, start); err != nil {
			http.Error(w, "serve content: unable to skip", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusPartialContent)
	_, _ = io.CopyN(w, content, partialLength) // just like http.ServeContent, not necessary to handle the error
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
