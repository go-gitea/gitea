// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"reflect"
	"strings"

	"gitea.dev/modules/ini" //nolint:depguard // wrapper for this package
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
	for _, sec := range append(rootCfg.Section("storage").ChildSections(), rootCfg.Section("storage")) {
		declareStorageOptions(sec)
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

type knownOptions struct {
	options       map[optionName]bool
	sections      map[string]bool
	sectionsByKey map[string][]string   // for keys in the wrong section
	similarKeys   map[optionName]string // for typos
	values        string                // of all options, they can refer to a key which isn't an option
}

func (p *iniConfigProvider) knownOptions() *knownOptions {
	known := &knownOptions{map[optionName]bool{}, map[string]bool{}, map[string][]string{}, map[optionName]string{}, ""}
	for k, defaultVal := range p.options.Range {
		name := k.(optionName) //nolint:forcetypeassert // the map has only this type
		section, key := name[0], name[1]
		if defaultVal != nil {
			known.sectionsByKey[key] = append(known.sectionsByKey[key], section)
			known.similarKeys[optionName{section, normalizeKeyName(key)}] = key
		}
		for section := range ini.SectionAndParents(section) { // subsections inherit the options, so they are also valid in the parents
			known.options[optionName{section, key}] = true
			known.sections[section] = true
		}
	}
	var values strings.Builder
	for _, sec := range p.ini.Sections() {
		for _, key := range sec.Keys() {
			values.WriteString(key.Value() + "\n")
		}
	}
	known.values = values.String()
	return known
}

func (known *knownOptions) reportUnknownKeys(sec *ini.Section) {
	for _, key := range sec.Keys() {
		name := optionName{sec.Name(), key.Name()}
		if known.options[name] || strings.Contains(known.values, "%("+key.Name()+")s") {
			continue
		}
		hint := ""
		if similar := known.similarKeys[optionName{sec.Name(), normalizeKeyName(key.Name())}]; similar != "" {
			hint = fmt.Sprintf(", did you mean `%s`?", optionName{sec.Name(), similar})
		} else if sections := known.sectionsByKey[key.Name()]; len(sections) == 1 {
			hint = fmt.Sprintf(", did you mean `%s`?", optionName{sections[0], key.Name()})
		}
		LogStartupProblem(1, log.WARN, "Unknown config option `%s` in line %d, it has no effect%s", name, key.Line(), hint)
	}
}

func normalizeKeyName(key string) string {
	return strings.ReplaceAll(strings.ToUpper(key), "_", "")
}

// reportUnknownOptions finds typos and options in the wrong section, it must be called after the settings have been loaded
func (p *iniConfigProvider) reportUnknownOptions() {
	declareSubsystemOptions(p)
	known := p.knownOptions()
	for _, sec := range p.ini.Sections() {
		name := sec.Name()
		switch {
		case name == "cron", strings.HasPrefix(name, "cron."): // see getCronSettings
		case name == "highlight.mapping", name == "federation": // the former may have any key, the latter is reported by removedSection
		case !known.sections[name] && len(sec.Keys()) > 0:
			LogStartupProblem(1, log.WARN, "Unknown config section `[%s]`, it has no effect", name)
		default:
			known.reportUnknownKeys(sec)
		}
	}
}

// reportUnknownKeys is for a section whose options are read completely at once
func reportUnknownKeys(sec ConfigSection) {
	if s, ok := sec.(*iniConfigSection); ok {
		if iniSec := s.cfg.ini.Section(s.name); iniSec != nil {
			s.cfg.knownOptions().reportUnknownKeys(iniSec)
		}
	}
}
