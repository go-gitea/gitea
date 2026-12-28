// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type RedisType struct {
	// Shared redis connection, used as the default for every redis-backed subsystem
	// (cache, session, queue, global lock, etc.) whose own connection string is left empty.
	// A per-subsystem connection value always takes precedence over this shared default.
	// When left empty, each subsystem keeps its previous behavior (no shared default).
	// e.g. `redis://127.0.0.1:6379/0` (or `redis+cluster://127.0.0.1:6379/0` for a Redis cluster)
	ConnStr string
}

// Redis represents the shared redis configuration. Its connection string is used
// as the default for every redis-backed subsystem (cache, session, queue, global
// lock) whose own connection string is empty. A per-subsystem value always wins.
var Redis *RedisType

func loadRedisFrom(rootCfg ConfigProvider) {
	Redis = &RedisType{} // make sure the Redis config is correctly loaded before it is accessed by other subsystems
	mustMapSetting(rootCfg, "redis", Redis)
}
