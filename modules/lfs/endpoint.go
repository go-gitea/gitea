// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	giturl "gitea.dev/modules/git/url"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// DetermineEndpoint determines an endpoint from the clone url or uses the specified LFS url.
func DetermineEndpoint(cloneurl, lfsurl string) *url.URL {
	if len(lfsurl) > 0 {
		return endpointFromURL(lfsurl)
	}
	return endpointFromCloneURL(cloneurl)
}

func IsLocalEndpoint(rawurl string) bool {
	if strings.HasPrefix(rawurl, "/") || filepath.IsAbs(rawurl) {
		return true
	}
	gitURL, err := giturl.ParseGitURL(rawurl)
	return err == nil && gitURL.Scheme == "file"
}

func endpointFromCloneURL(rawurl string) *url.URL {
	ep := endpointFromURL(rawurl)
	if ep == nil {
		return ep
	}

	ep.Path = strings.TrimSuffix(ep.Path, "/")

	if ep.Scheme == "file" {
		return ep
	}

	if path.Ext(ep.Path) == ".git" {
		ep.Path += "/info/lfs"
	} else {
		ep.Path += ".git/info/lfs"
	}

	return ep
}

func endpointFromURL(rawurl string) *url.URL {
	if rawurl == "" {
		return nil
	}

	if strings.HasPrefix(rawurl, "/") {
		return endpointFromLocalPath(rawurl)
	}

	gitURL, err := giturl.ParseGitURL(rawurl)
	if err != nil {
		log.Error("lfs.endpointFromUrl: %v", err)
		return nil
	}
	u := gitURL.URL

	switch u.Scheme {
	case "http", "https":
		return u
	case "git":
		u.Scheme = "https"
		return u
	case "ssh", "git+ssh":
		u.Scheme = "https"                                // is it possible http?
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port()) // remove ssh port if any, keeping IPv6 brackets
		u.Path = "/" + strings.TrimPrefix(u.Path, "/")
		u.User = nil
		return u
	case "file":
		if !strings.HasPrefix(u.Path, "/") && !filepath.IsAbs(u.Path) {
			return nil // a relative path would resolve against the server's working directory
		}
		return u
	default:
		log.Error("lfs.endpointFromUrl: unknown url")
		return nil
	}
}

// endpointFromLocalPath also resolves paths that do not exist: failing for them would tell users without the local import permission which paths exist
func endpointFromLocalPath(path string) *url.URL {
	var slash string
	if abs, err := filepath.Abs(path); err == nil {
		if !strings.HasPrefix(abs, "/") {
			slash = "/"
		}
		path = abs
	}

	var gitpath string
	if filepath.Base(path) == ".git" {
		gitpath = path
		path = filepath.Dir(path)
	} else {
		gitpath = filepath.Join(path, ".git")
	}

	if _, err := os.Stat(gitpath); err == nil {
		path = gitpath
	}

	path = "file://" + slash + util.PathEscapeSegments(filepath.ToSlash(path))

	u, _ := url.Parse(path)

	return u
}
