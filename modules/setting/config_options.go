// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"reflect"
	"strings"

	"gitea.dev/modules/log"
)

// optionName is the section and the key of an option
type optionName [2]string

func (n optionName) String() string { return fmt.Sprintf("[%s].%s", n[0], n[1]) }

// registerOption remembers which options Gitea knows, to report the unknown ones in app.ini
func (p *iniConfigProvider) registerOption(section, key, defaultVal string, hasDefault bool) {
	name := optionName{section, key}
	if !hasDefault {
		p.options.LoadOrStore(name, nil)
	} else if old, loaded := p.options.LoadOrStore(name, defaultVal); loaded && old == nil {
		p.options.Store(name, defaultVal)
	}
}

// declareOptions is for options which are only read under some condition, otherwise they would be reported as unknown
func declareOptions(sec ConfigSection, keys ...string) {
	for _, key := range keys {
		sec.HasKey(key)
	}
}

// declareOptionsOf declares the options of a struct which could be passed to ConfigSection.MapTo
func declareOptionsOf(sec ConfigSection, setting any) {
	if s, ok := sec.(*iniConfigSection); ok {
		if err := s.mapToStruct(reflect.ValueOf(setting).Elem(), false); err != nil {
			log.Fatal("Failed to declare %s settings: %v", sec.Name(), err)
		}
	}
}

// declareSubsystemOptions declares the options which are read after the settings have been loaded, or only if they are used
func declareSubsystemOptions(rootCfg ConfigProvider) {
	for _, sec := range append(rootCfg.Section("storage").ChildSections(), rootCfg.Section("storage"), rootCfg.Section("attachment"),
		rootCfg.Section("lfs"), rootCfg.Section("avatar"), rootCfg.Section("repo-avatar"), rootCfg.Section("packages"),
		rootCfg.Section("actions.artifacts"), rootCfg.Section("repo-archive")) {
		declareOptions(sec, "STORAGE_TYPE", "PATH")
		declareOptionsOf(sec, &S3StorageConfig{})
		declareOptionsOf(sec, &AzureBlobStorageConfig{})
	}
	for _, sec := range append(rootCfg.Section("log").ChildSections(), rootCfg.Section("log.console")) {
		opts := defaultLogWriterOptions()
		declareOptions(sec, "MODE")
		declareOptionsOf(sec, &opts)
	}
	for _, sec := range append(rootCfg.Section("queue").ChildSections(), rootCfg.Section("queue")) {
		opts := defaultQueueSettings()
		declareOptionsOf(sec, &opts)
	}
	declareOptions(rootCfg.Section("log"), "logger.default.MODE", "logger.access.MODE", "logger.router.MODE", "logger.xorm.MODE")
	declareOptions(rootCfg.Section(""), "WORK_PATH", "I_AM_BEING_UNSAFE_RUNNING_AS_ROOT")

	// these had been written by Gitea's install page or docker images, they have no effect but aren't a mistake of the user
	declareOptions(rootCfg.Section("database"), "CHARSET")
	declareOptions(rootCfg.Section("log"), "REDIRECT_MACARON_LOG", "MACARON")
	declareOptions(rootCfg.Section("openid"), "ENABLE_OPENID_SIGNIN", "ENABLE_OPENID_SIGNUP")
	declareOptions(rootCfg.Section("repository.local"), "LOCAL_COPY_PATH")
	declareOptions(rootCfg.Section("repository.upload"), "TEMP_PATH")
	declareOptions(rootCfg.Section("server"), "OFFLINE_MODE")
}

// reportUnknownOptions finds typos and options in the wrong section, it must be called after the settings have been loaded
func (p *iniConfigProvider) reportUnknownOptions() {
	declareSubsystemOptions(p)
	known := map[optionName]bool{}
	knownSections := map[string]bool{}
	sectionsByKey := map[string][]string{}
	similarKeys := map[optionName]string{}
	for k, defaultVal := range p.options.Range {
		name := k.(optionName) //nolint:forcetypeassert // the map has only this type
		section, key := name[0], name[1]
		if defaultVal != nil {
			sectionsByKey[key] = append(sectionsByKey[key], section)
			similarKeys[optionName{section, normalizeKeyName(key)}] = key
		}
		for { // subsections inherit the options of their parent sections, so an option is also valid there
			known[optionName{section, key}] = true
			knownSections[section] = true
			i := strings.LastIndexByte(section, '.')
			if i < 0 {
				break
			}
			section = section[:i]
		}
	}

	var values strings.Builder
	for _, sec := range p.ini.Sections() {
		for _, key := range sec.Keys() {
			values.WriteString(key.Value() + "\n")
		}
	}
	isReferenced := func(key string) bool { return strings.Contains(values.String(), "%("+key+")s") }

	for _, sec := range p.ini.Sections() {
		section := sec.Name()
		switch {
		case section == "cron", strings.HasPrefix(section, "cron."): // see getCronSettings
			continue
		case section == "highlight.mapping", section == "federation": // the former may have any key, the latter is reported by removedSection
			continue
		case !knownSections[section] && len(sec.Keys()) > 0:
			LogStartupProblem(1, log.WARN, "Unknown config section `[%s]`, it has no effect", section)
			continue
		}
		for _, key := range sec.Keys() {
			name := optionName{section, key.Name()}
			if known[name] || isReferenced(key.Name()) {
				continue
			}
			hint := ""
			if similar := similarKeys[optionName{section, normalizeKeyName(key.Name())}]; similar != "" {
				hint = fmt.Sprintf(", did you mean `%s`?", optionName{section, similar})
			} else if sections := sectionsByKey[key.Name()]; len(sections) == 1 {
				hint = fmt.Sprintf(", did you mean `%s`?", optionName{sections[0], key.Name()})
			}
			LogStartupProblem(1, log.WARN, "Unknown config option `%s` in line %d, it has no effect%s", name, key.Line(), hint)
		}
	}
}

func normalizeKeyName(key string) string {
	return strings.ReplaceAll(strings.ToUpper(key), "_", "")
}

// reportUnknownKeys is for a section whose options are read completely at once
func reportUnknownKeys(sec ConfigSection) {
	s, ok := sec.(*iniConfigSection)
	if !ok {
		return
	}
	iniSec := s.cfg.ini.Section(s.name)
	if iniSec == nil {
		return
	}
	for _, key := range iniSec.Keys() {
		name := optionName{s.name, key.Name()}
		if _, ok := s.cfg.options.Load(name); !ok {
			LogStartupProblem(1, log.WARN, "Unknown config option `%s` in line %d, it has no effect", name, key.Line())
		}
	}
}
