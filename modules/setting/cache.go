// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"math"
	"time"

	"gitea.dev/modules/util"
)

// Cache represents cache settings
type Cache struct {
	Adapter  string        `enum:"memory,redis,memcache,twoqueue"`
	Interval int           // GC
	Conn     string        `ini:"HOST"`
	TTL      time.Duration `ini:"ITEM_TTL"`
}

// CacheService the global cache
var CacheService = struct {
	Cache `ini:"cache"`

	LastCommit struct {
		TTL time.Duration `ini:"ITEM_TTL"`
	} `ini:"cache.last_commit"`
}{
	Cache: Cache{
		Adapter:  "memory",
		Interval: 60,
		TTL:      16 * time.Hour,
	},
	LastCommit: struct {
		TTL time.Duration `ini:"ITEM_TTL"`
	}{
		TTL: 8760 * time.Hour,
	},
}

var defaultCacheService = CacheService

func loadCacheFrom(rootCfg ConfigProvider) {
	CacheService = defaultCacheService
	mustMapSetting(rootCfg, "cache", &CacheService)

	switch CacheService.Adapter {
	case "memory":
		CacheService.Conn = ""
	case "redis":
		CacheService.Conn = util.IfZero(CacheService.Conn, Redis.ConnStr)
	case "twoqueue":
		CacheService.Conn = util.IfZero(CacheService.Conn, "50000")
	}
}

// TTLSeconds returns the item TTL in seconds, negative when ITEM_TTL disables caching
func (c Cache) TTLSeconds() int64 {
	return ttlSeconds(c.TTL)
}

// LastCommitCacheTTLSeconds returns the last commit item TTL in seconds, negative when ITEM_TTL disables caching
func LastCommitCacheTTLSeconds() int64 {
	return ttlSeconds(CacheService.LastCommit.TTL)
}

func ttlSeconds(ttl time.Duration) int64 {
	if ttl < 0 {
		return -1
	}
	return int64(math.Ceil(ttl.Seconds()))
}
