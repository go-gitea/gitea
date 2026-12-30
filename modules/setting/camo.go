// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"gitea.dev/modules/log"
)

var Camo = withDefaults(struct {
	Enabled   bool
	ServerURL string `ini:"SERVER_URL"`
	HMACKey   string `ini:"HMAC_KEY"`
	Always    bool
}{}, "camo")

var defaultCamo = Camo

func loadCamoFrom(rootCfg ConfigProvider) {
	Camo = defaultCamo
	mustMapSetting(rootCfg, "camo", &Camo)
	if Camo.Enabled {
		if Camo.ServerURL == "" || Camo.HMACKey == "" {
			log.Fatal(`Camo settings require "SERVER_URL" and HMAC_KEY`)
		}
	}
}
