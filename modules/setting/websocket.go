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
	PubsubType    string `enum:"memory,redis"`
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
