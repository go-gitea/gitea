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
	serverURL := strings.TrimSuffix(setting.Camo.ServerURL, "/") + "/" // without the slash, look-alike hosts like "https://camo.example.com.evil" would match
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
	if setting.Camo.Enabled {
		link = strings.TrimSpace(link) // the sanitizer trims it too, so the browser loads the trimmed link
		absLink := link
		if httplib.IsSchemeRelativeURL(link) {
			appScheme, _, _ := strings.Cut(setting.AppURL, "//")
			absLink = appScheme + "//" + link[2:]
		}
		lnkURL, err := url.Parse(absLink)
		if err != nil && !strings.HasPrefix(absLink, "data:") || // browsers still load some unparsable links, and the sanitizer doesn't check "srcset"
			err == nil && (lnkURL.Scheme == "http" || lnkURL.Scheme == "https") && !strings.HasPrefix(absLink, setting.AppURL) &&
				(setting.Camo.Always || lnkURL.Scheme != "https") {
			return CamoEncode(absLink)
		}
	}
	return link
}
