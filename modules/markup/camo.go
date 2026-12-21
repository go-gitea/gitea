// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"net/url"
	"strings"

	"gitea.dev/modules/httplib"
	"gitea.dev/modules/setting"
)

// CamoEncode encodes a lnk to fit with the go-camo and camo proxy links. The purposes of camo-proxy are:
// 1. Allow accessing "http://" images on a HTTPS site by using the "https://" URLs provided by camo-proxy.
// 2. Hide the visitor's real IP (protect privacy) when accessing external images.
func CamoEncode(link string) string {
	serverURL := strings.TrimSuffix(setting.Camo.ServerURL, "/") + "/" // match the proxy URL at a path boundary
	if strings.HasPrefix(link, serverURL) {
		return link
	}

	mac := hmac.New(sha1.New, []byte(setting.Camo.HMACKey))
	_, _ = mac.Write([]byte(link)) // hmac does not return errors
	macSum := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	encodedURL := base64.RawURLEncoding.EncodeToString([]byte(link))

	return serverURL + macSum + "/" + encodedURL
}

func camoHandleLink(link string) string {
	if !setting.Camo.Enabled {
		return link
	}
	link = strings.TrimSpace(link)
	if httplib.IsSchemeRelativeURL(link) {
		appScheme, _, _ := strings.Cut(setting.AppURL, "//")
		link = appScheme + "//" + link[2:]
	}
	if strings.HasPrefix(link, "data:") || strings.HasPrefix(link, setting.AppURL) {
		return link
	}
	lnkURL, err := url.Parse(link)
	if err != nil {
		return CamoEncode(link) // browsers can load links that net/url rejects
	}
	if lnkURL.Scheme == "http" || (lnkURL.Scheme == "https" && setting.Camo.Always) {
		return CamoEncode(link)
	}
	return link
}
