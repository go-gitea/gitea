// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package public

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"gitea.dev/modules/assetfs"
	"gitea.dev/modules/container"
	"gitea.dev/modules/httpcache"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/go-chi/cors"
)

func CustomAssets() *assetfs.Layer {
	return assetfs.Local("custom", setting.CustomPath, "public")
}

func AssetFS() *assetfs.LayeredFS {
	return assetfs.Layered(CustomAssets(), BuiltinAssets())
}

func AssetsCors() func(next http.Handler) http.Handler {
	// static assets need to be served for external renders (sandboxed)
	return cors.Handler(cors.Options{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"HEAD", "GET"},
		MaxAge:         3600 * 24,
	})
}

// FileHandlerFunc implements the static handler for serving files in "public" assets
func FileHandlerFunc() http.HandlerFunc {
	assetFS := AssetFS()
	return func(resp http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			resp.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		handleRequest(resp, req, http.FS(assetFS), req.URL.Path)
	}
}

// parseAcceptEncoding parse Accept-Encoding: deflate, gzip;q=1.0, *;q=0.5 as compress methods
func parseAcceptEncoding(val string) container.Set[string] {
	parts := strings.Split(val, ";")
	types := make(container.Set[string])
	for v := range strings.SplitSeq(parts[0], ",") {
		types.Add(strings.TrimSpace(v))
	}
	return types
}

// setWellKnownContentType will set the Content-Type if the file is a well-known type.
// See the comments of DetectWellKnownMimeType
func setWellKnownContentType(w http.ResponseWriter, file string) {
	mimeType := DetectWellKnownMimeType(path.Ext(file))
	if mimeType != "" {
		w.Header().Set("Content-Type", mimeType)
	}
}

func handleRequest(w http.ResponseWriter, req *http.Request, fs http.FileSystem, file string) {
	// actually, fs (http.FileSystem) is designed to be a safe interface, relative paths won't bypass its parent directory, it's also fine to do a clean here
	f, err := fs.Open(util.PathJoinRelX(file))
	if err != nil {
		if os.IsNotExist(err) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		log.Error("[Static] Open %q failed: %v", file, err)
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		log.Error("[Static] %q exists, but fails to open: %v", file, err)
		return
	}

	if fi.IsDir() {
		// Serve "index.html" for directories, like http.FileServer does, but keep
		// directory listings disabled: a directory without an index file is a 404.
		indexFile, err := fs.Open(util.PathJoinRelX(file, "index.html"))
		if err != nil {
			if os.IsNotExist(err) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			log.Error("[Static] Open index file in %q failed: %v", file, err)
			return
		}
		defer indexFile.Close()

		indexFi, err := indexFile.Stat()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			log.Error("[Static] Index file in %q exists, but fails to stat: %v", file, err)
			return
		}
		if indexFi.IsDir() {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		if !strings.HasSuffix(file, "/") {
			// Redirect to the directory URL so that relative links in the
			// index file resolve against the directory, not its parent.
			target := (&url.URL{Path: file + "/", RawQuery: req.URL.RawQuery}).String()
			http.Redirect(w, req, target, http.StatusMovedPermanently)
			return
		}
		servePublicAsset(w, req, indexFi, indexFi.ModTime(), indexFile)
		return
	}

	servePublicAsset(w, req, fi, fi.ModTime(), f)
}

// servePublicAsset serve http content
func servePublicAsset(w http.ResponseWriter, req *http.Request, fi os.FileInfo, modtime time.Time, content io.ReadSeeker) {
	setWellKnownContentType(w, fi.Name())
	httpcache.SetCacheControlInHeader(w.Header(), httpcache.CacheControlForPublicStatic())
	encodings := parseAcceptEncoding(req.Header.Get("Accept-Encoding"))
	fiEmbedded, _ := fi.(assetfs.EmbeddedFileInfo)
	if encodings.Contains("gzip") && fiEmbedded != nil {
		// try to provide gzip content directly from bindata
		if gzipBytes, ok := fiEmbedded.GetGzipContent(); ok {
			rdGzip := bytes.NewReader(gzipBytes)
			// all gzipped static files (from bindata) are managed by Gitea, so we can make sure every file has the correct ext name
			// then we can get the correct Content-Type, we do not need to do http.DetectContentType on the decompressed data
			if w.Header().Get("Content-Type") == "" {
				w.Header().Set("Content-Type", "application/octet-stream")
			}
			w.Header().Set("Content-Encoding", "gzip")
			http.ServeContent(w, req, fi.Name(), modtime, rdGzip)
			return
		}
	}
	http.ServeContent(w, req, fi.Name(), modtime, content)
}
