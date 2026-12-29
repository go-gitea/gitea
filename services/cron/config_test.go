// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/custom/conf"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDocumentedOptions checks that all options are in app.example.ini and that its default values are used
func TestDocumentedOptions(t *testing.T) {
	defer test.MockVariableValue(&setting.CfgProvider)()
	defer test.MockVariableValue(&setting.StartupProblems, nil)()
	workPath := t.TempDir()
	defer test.MockVariableValue(&setting.AppWorkPath, workPath)()

	example, sections := map[string]string{}, ""
	section := "DEFAULT"
	for line := range strings.Lines(conf.ExampleINI) {
		line = strings.TrimSpace(strings.TrimPrefix(line, ";"))
		if name, ok := strings.CutPrefix(line, "["); ok {
			section = strings.TrimSuffix(name, "]")
			if !strings.HasPrefix(section, "egress.") { // rules can't be empty
				sections += line + "\n"
			}
		} else if key, value, ok := strings.Cut(line, " ="); ok && !strings.HasPrefix(line, ";") {
			assert.NotContains(t, example, section+" "+key, "[%s].%s is listed twice", section, key)
			example[section+" "+key] = strings.TrimSpace(value)
		}
	}

	var err error
	setting.CfgProvider, err = setting.NewConfigProviderFromData(sections)
	require.NoError(t, err)
	setting.ValidateSettings()
	defer test.MockVariableValue(&setting.LFS.StartServer, true)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()
	CheckConfig()

	for _, opt := range setting.DeclaredOptions() {
		value, ok := example[opt.Section+" "+opt.Key]
		for section, documentedIn := range map[string][]string{ // these sections have the same options, they are only documented once
			"":       {"attachment"}, // all storage sections
			"queue.": {"queue"},
			"log.":   {"log.%(WriterMode)", "log.console", "log.file", "log.conn"},
		} {
			for _, name := range documentedIn {
				_, documented := example[name+" "+opt.Key]
				ok = ok || documented && strings.HasPrefix(opt.Section, section)
			}
		}
		assert.True(t, ok, "[%s].%s is missing in app.example.ini", opt.Section, opt.Key)
		isSample := strings.HasPrefix(opt.Section, "markup.") || strings.HasPrefix(opt.Section, "storage.")
		if value != "" && !isSample {
			assert.Equal(t, strings.TrimSuffix(value, ","), strings.TrimPrefix(filepath.ToSlash(opt.Default), filepath.ToSlash(workPath)+"/"), "default value of [%s].%s", opt.Section, opt.Key)
		}
	}
}
