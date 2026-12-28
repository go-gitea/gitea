// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"gitea.dev/modules/log"
	"gitea.dev/modules/nosql"
	"gitea.dev/modules/util"
)

// GlobalLock represents configuration of global lock
var GlobalLock = struct {
	// Lock service type, could be memory or redis
	ServiceType string

	// Ignored for the "memory" type. For "redis", default to [redis] CONN_STR.
	ServiceConnStr string
}{
	ServiceType: "memory",
}

var defaultGlobalLock = GlobalLock

func loadGlobalLockFrom(rootCfg ConfigProvider) {
	GlobalLock = defaultGlobalLock
	mustMapSetting(rootCfg, "global_lock", &GlobalLock)
	switch GlobalLock.ServiceType {
	case "memory":
	case "redis":
		connStr := util.IfZero(GlobalLock.ServiceConnStr, Redis.ConnStr)
		if connStr == "" {
			log.Fatal("SERVICE_CONN_STR is empty for redis")
		}
		u := nosql.ToRedisURI(connStr)
		if u == nil {
			log.Fatal("SERVICE_CONN_STR %s is not a valid redis connection string", connStr)
		}
		GlobalLock.ServiceConnStr = connStr
	default:
		log.Fatal("Unknown sync lock service type: %s", GlobalLock.ServiceType)
	}
}
