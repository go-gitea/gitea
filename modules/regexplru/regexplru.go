// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package regexplru

import (
	"regexp"
	"regexp/syntax"
	"sync"

	"gitea.dev/modules/util"

	lru "github.com/hashicorp/golang-lru/v2"
)

type lruItem struct {
	regexp *regexp.Regexp
	err    error
}

type RegexpCache struct {
	lruCache *lru.Cache[string, *lruItem]
}

func NewCache(size int) *RegexpCache {
	lruCache, _ := lru.New[string, *lruItem](size)
	return &RegexpCache{lruCache: lruCache}
}

// user patterns run against whole documents, matching costs time per input byte and instruction
const maxInsts = 500

func IsTooComplex(expr string) bool {
	if len(expr) > 1024 { // compiling a huge pattern to count its instructions is costly by itself
		return true
	}
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return false
	}
	prog, err := syntax.Compile(re.Simplify())
	return err == nil && len(prog.Inst) > maxInsts
}

// GetCompiled works like regexp.Compile but refuses too complex patterns, the compiled expr or error is stored in LRU cache
func (regexpCache *RegexpCache) GetCompiled(expr string) (r *regexp.Regexp, err error) {
	v, ok := regexpCache.lruCache.Get(expr)
	if !ok {
		if IsTooComplex(expr) {
			err = util.ErrorWrap(util.ErrUnprocessableContent, "regexp is too complex")
		} else {
			r, err = regexp.Compile(expr)
		}
		regexpCache.lruCache.Add(expr, &lruItem{regexp: r, err: err})
		return r, err
	}
	return v.regexp, v.err
}

var (
	UserCache   = sync.OnceValue(func() *RegexpCache { return NewCache(1000) })
	SystemCache = sync.OnceValue(func() *RegexpCache { return NewCache(1000) })
)
