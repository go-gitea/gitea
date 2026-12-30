// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"reflect"
	"strings"

	"gitea.dev/modules/log"
)

// GetCronSettings maps the cron subsection to the provided config
func GetCronSettings(name string, config any) (any, error) {
	return getCronSettings(CfgProvider, name, config)
}

func getCronSettings(rootCfg ConfigProvider, name string, config any) (any, error) {
	if err := rootCfg.Section("cron." + name).MapTo(config); err != nil {
		return config, err
	}

	typ := reflect.TypeOf(config).Elem()
	val := reflect.ValueOf(config).Elem()

	for i := 0; i < typ.NumField(); i++ {
		field := val.Field(i)
		tpField := typ.Field(i)
		if tpField.Type.Kind() == reflect.Struct && tpField.Anonymous {
			if err := rootCfg.Section("cron." + name).MapTo(field.Addr().Interface()); err != nil {
				return config, err
			}
		}
	}

	return config, nil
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
