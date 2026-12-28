// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

const (
	PubsubTypeMemory = "memory"
	PubsubTypeRedis  = "redis"
)

// Websocket holds the settings for the websocket event delivery. The pubsub
// backend is scoped to websocket messages only, it is not a general-purpose
// pubsub service.
type WebsocketConfig struct {
	// Backend used to fan out websocket events.
	// "memory" works for a single process, use "redis" when running multiple Gitea processes.
	PubsubType string `enum:"memory,redis"`

	// Redis connection string, used when PUBSUB_TYPE = redis
	// e.g. redis://127.0.0.1:6379/0
	// When PUBSUB_TYPE is `redis` and this is left empty, it falls back to the shared [redis] CONN_STR.
	PubsubConnStr string
}

var Websocket = WebsocketConfig{
	PubsubType: PubsubTypeMemory,
}

var defaultWebsocket = Websocket

func loadWebsocketFrom(rootCfg ConfigProvider) {
	Websocket = defaultWebsocket
	mustMapSetting(rootCfg, "websocket", &Websocket)
	if Websocket.PubsubType == PubsubTypeRedis {
		Websocket.PubsubConnStr = util.IfZero(Websocket.PubsubConnStr, Redis.ConnStr)
		if Websocket.PubsubConnStr == "" {
			log.Fatal("[websocket].PUBSUB_CONN_STR is required when PUBSUB_TYPE = redis")
		}
	}
}
