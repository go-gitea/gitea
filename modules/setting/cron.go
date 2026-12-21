// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// GetCronSettings maps the cron subsection to the provided config
func GetCronSettings(name string, config any) {
	getCronSettings(CfgProvider, name, config)
}

func getCronSettings(rootCfg ConfigProvider, name string, config any) {
	sec := rootCfg.Section("cron." + name)
	sec.MapTo(config)
	reportUnknownKeys(sec)
}
