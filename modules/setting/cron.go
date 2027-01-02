// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"reflect"
	"strings"

	"gitea.dev/modules/log"
)

// GetCronSettings maps the cron subsection to the provided config
func GetCronSettings(name string, config any) {
	getCronSettings(CfgProvider, name, config)
}

func getCronSettings(rootCfg ConfigProvider, name string, config any) {
	applyDefaults(reflect.ValueOf(config).Elem(), "cron."+name)
	rootCfg.Section("cron." + name).MapTo(config)
}

// CheckCronSections must be called after GetCronSettings has been called for all tasks
func CheckCronSections(isTask func(name string) bool) {
	if p, ok := CfgProvider.(*iniConfigProvider); ok {
		p.checkCronSections(isTask)
		p.checkDocumentedOptions()
	}
}

func (p *iniConfigProvider) checkCronSections(isTask func(name string) bool) {
	known := p.knownOptions()
	for _, sec := range p.ini.Sections() {
		if name, ok := strings.CutPrefix(sec.Name(), "cron."); ok && isTask(name) {
			known.reportUnknownKeys(sec)
		} else if ok {
			LogStartupProblem(1, log.WARN, "Config section [%s] doesn't match any available cron task and is ignored", sec.Name())
		}
	}
}
