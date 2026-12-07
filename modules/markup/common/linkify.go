// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
)

func NewLinkifyParser() parser.Extension {
	return extension.NewLinkifyParser(
		extension.WithURLRegexp(GlobalVars().LinkifyRegex),
		extension.WithWWWRegexp(GlobalVars().wwwURLRegexp),
	)
}
