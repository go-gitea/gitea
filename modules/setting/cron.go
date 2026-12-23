// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strings"

	"gitea.dev/modules/log"
)

// GetCronSettings maps the cron subsection to the provided config
func GetCronSettings(name string, config any) {
	getCronSettings(CfgProvider, name, config)
}

func getCronSettings(rootCfg ConfigProvider, name string, config any) {
	sec := rootCfg.Section("cron." + name)
	sec.MapTo(config)
	reportUnknownKeys(sec)
}

func CheckCronSections(isTask func(name string) bool) {
	checkCronSections(CfgProvider, isTask)
}

func checkCronSections(rootCfg ConfigProvider, isTask func(name string) bool) {
	for _, section := range rootCfg.Sections() {
		if name, ok := strings.CutPrefix(section.Name(), "cron."); ok && !isTask(name) {
			LogStartupProblem(1, log.WARN, "Config section [%s] doesn't match any available cron task and is ignored", section.Name())
		}
	}
}
