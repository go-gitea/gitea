// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strconv"

	"gitea.dev/modules/log"
)

var Camo = struct {
	// Proxy external images through camo
	Enabled bool

	// url to a camo image proxy, it **is required** if camo is enabled.
	ServerURL string `ini:"SERVER_URL"`

	// HMAC to encode urls with, it **is required** if camo is enabled.
	HMACKey string `ini:"HMAC_KEY"`

	// Set to true to use camo for https too lese only non https urls are proxyed
	// ALLWAYS is deprecated and will be removed in the future
	Always bool
}{}

var defaultCamo = Camo

func loadCamoFrom(rootCfg ConfigProvider) {
	Camo = defaultCamo
	mustMapSetting(rootCfg, "camo", &Camo)
	if Camo.Enabled {
		oldValue := rootCfg.Section("camo").Key("ALLWAYS").String()
		if oldValue != "" {
			LogStartupProblem(1, log.WARN, "camo.ALLWAYS is deprecated, use camo.ALWAYS instead")
			Camo.Always, _ = strconv.ParseBool(oldValue)
		}

		if Camo.ServerURL == "" || Camo.HMACKey == "" {
			log.Fatal(`Camo settings require "SERVER_URL" and HMAC_KEY`)
		}
	}
}
