// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// GetCronSettings maps the cron subsection to the provided config
func GetCronSettings(name string, config any) (any, error) {
	return getCronSettings(CfgProvider, name, config)
}

func getCronSettings(rootCfg ConfigProvider, name string, config any) (any, error) {
	sec := rootCfg.Section("cron." + name)
	if err := sec.MapTo(config); err != nil {
		return config, err
	}
	reportUnknownKeys(sec)
	return config, nil
}
