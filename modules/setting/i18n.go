// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

var (
	// I18n settings
	Langs []string
	Names []string
)

func loadI18nFrom(rootCfg ConfigProvider) {
	opts := withDefaults(struct {
		Langs []string
		Names []string
	}{}, "i18n")
	mustMapSetting(rootCfg, "i18n", &opts)
	Langs, Names = opts.Langs, opts.Names
}
