// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bleve

import (
	"gitea.dev/modules/util"

	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/analysis/token/camelcase"
	"github.com/blevesearch/bleve/v2/registry"
)

const camelCaseKeepWholeName = "camelCaseKeepWhole"

// camelCaseKeepWholeFilter behaves like bleve's built-in "camelCase" token filter,
// it also uses the whole word for a token. For example: when indexing "someThing",
// CamelCaseFilter only emits "some" and "thing", this filter also emits "something".
// It is questionable why the "issue indexer" used the CamelCaseFilter, it just can't search "someThing".
// To avoid breaking existing user experiences, this "whole token filter" is introduced to make the full word can be searched.
type camelCaseKeepWholeFilter struct {
	inner *camelcase.CamelCaseFilter
}

func (f *camelCaseKeepWholeFilter) Filter(input analysis.TokenStream) analysis.TokenStream {
	rv := make(analysis.TokenStream, 0, len(input))
	nextPosition := 1
	for _, token := range input {
		split := f.inner.Filter(analysis.TokenStream{token})
		for i, part := range split {
			part.Position = nextPosition + i
		}
		rv = append(rv, split...)
		if len(split) > 1 { // a copy of an unsplit word would make phrase search branch at its position
			token.Position = nextPosition // line up with the first sub-word
			rv = append(rv, token)
		}
		nextPosition += len(split)
	}
	return rv
}

func camelCaseKeepWholeFilterConstructor(_ map[string]any, _ *registry.Cache) (analysis.TokenFilter, error) {
	return &camelCaseKeepWholeFilter{inner: camelcase.NewCamelCaseFilter()}, nil
}

func init() {
	util.MustNoError(registry.RegisterTokenFilter(camelCaseKeepWholeName, camelCaseKeepWholeFilterConstructor))
}
