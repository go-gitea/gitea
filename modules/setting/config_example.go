// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gitea.dev/custom/conf"
	"gitea.dev/modules/ini" //nolint:depguard // wrapper for this package
	"gitea.dev/modules/util"
)

// an option in app.example.ini is commented by one semicolon, documentation and samples by more, or by a semicolon and a space
var (
	exampleOptionPattern     = regexp.MustCompile(`(?m)^;(\[|[A-Za-z][\w.-]* *=)`)
	exampleAnnotationPattern = regexp.MustCompile(`^;; ?@([\w-]+)(?:: *(.+))?$`)
	exampleOptionRefPattern  = regexp.MustCompile(`^\[([\w.-]+)\]\.([\w.-]+)$`)
)

var errNotURL = errors.New("is not a valid URL")

// optionRules are the annotations of an option, they are explained at the top of app.example.ini
type optionRules struct {
	enum       []string
	validation []string
	basePath   *string     // relative paths are based on it
	replacedBy *optionName // for deprecated options
}

type exampleConfigFile struct {
	*ini.File
	rules      map[optionName]*optionRules
	deprecated []optionName
}

var exampleConfig = sync.OnceValue(func() *exampleConfigFile {
	cfg, err := parseExampleConfig(conf.ExampleINI)
	if err != nil {
		panic(fmt.Sprintf("app.example.ini is invalid: %v", err))
	}
	return cfg
})

func parseExampleConfig(content string) (*exampleConfigFile, error) {
	content = exampleOptionPattern.ReplaceAllString(content, "$1")
	file, err := ini.Parse(content)
	if err != nil {
		return nil, err
	}
	cfg := &exampleConfigFile{File: file, rules: map[optionName]*optionRules{}}
	section, rules := ini.DefaultSection, &optionRules{}
	hasAnnotation := false
	for i, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if match := exampleAnnotationPattern.FindStringSubmatch(line); match != nil {
			if err := rules.add(match[1], match[2]); err != nil {
				return nil, fmt.Errorf("line %d: %w", i+1, err)
			}
			hasAnnotation = true
			continue
		}
		key, _, isOption := strings.Cut(line, "=")
		isSection := strings.HasPrefix(line, "[")
		if strings.HasPrefix(line, ";") || !isSection && !isOption && line != "" {
			continue
		}
		if !isOption && hasAnnotation {
			return nil, fmt.Errorf("line %d: the annotation above has no option", i+1)
		}
		if isSection {
			section = strings.Trim(line, "[]")
		} else if isOption {
			name := optionName{section, strings.TrimSpace(key)}
			if cfg.rules[name] != nil {
				return nil, fmt.Errorf("line %d: %s is listed twice", i+1, name)
			}
			cfg.rules[name] = rules
			if rules.replacedBy != nil {
				cfg.deprecated = append(cfg.deprecated, name)
			}
			rules, hasAnnotation = &optionRules{}, false
		}
	}
	return cfg, nil
}

func (r *optionRules) add(name, args string) error {
	list := strings.Split(args, ",")
	for i := range list {
		list[i] = strings.TrimSpace(list[i])
	}
	basePath := map[string]*string{"app-data-path": &AppDataPath, "work-path": &AppWorkPath, "custom-path": &CustomPath}[name]
	switch {
	case basePath != nil && args == "":
		r.basePath = basePath
	case name == "enum" && args != "":
		r.enum = list
	case name == "validation" && args != "":
		r.validation = list
		for _, rule := range list {
			if _, isNumber := parseConfigInt(rule); isNumber != nil && !slices.Contains([]string{"empty", "positive", "negative", "size", "url"}, rule) {
				return fmt.Errorf("unknown validation rule %q", rule)
			}
		}
	case name == "deprecated" && exampleOptionRefPattern.MatchString(args):
		match := exampleOptionRefPattern.FindStringSubmatch(args)
		r.replacedBy = &optionName{match[1], match[2]}
	default:
		return fmt.Errorf("invalid annotation @%s: %q", name, args)
	}
	return nil
}

func (r *optionRules) isValidNumber(v int64) bool {
	return len(r.validation) == 0 || slices.ContainsFunc(r.validation, func(rule string) bool {
		number, err := parseConfigInt(rule)
		return err == nil && v == number || rule == "positive" && v > 0 || rule == "negative" && v < 0
	})
}

func (r *optionRules) validationError() error {
	return fmt.Errorf("is not one of: %s", strings.Join(r.validation, ", "))
}

func (r *optionRules) absPath(path string) string {
	if r.basePath == nil || path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(*r.basePath, path)
}

func (r *optionRules) makePathsAbs(field reflect.Value) {
	if r.basePath == nil {
		return
	}
	if paths, ok := reflect.TypeAssert[[]string](field); ok {
		paths = slices.Clone(paths) // it can be the slice of the default value
		for i, path := range paths {
			paths[i] = r.absPath(path)
		}
		field.Set(reflect.ValueOf(paths))
		return
	}
	field.SetString(r.absPath(field.String()))
}

// optionRulesOf returns nil if the option isn't in app.example.ini
func optionRulesOf(section, key string) *optionRules {
	sections := []string{util.IfZero(section, ini.DefaultSection)}
	group, _, _ := strings.Cut(section, ".")
	switch group { // the sections of these groups have the same options, they are only documented once
	case "log":
		sections = append(sections, "log.%(WriterMode)", "log.console", "log.file", "log.conn")
	case "queue":
		sections = append(sections, "queue")
	case "markup":
		sections = append(sections, util.Iif(strings.HasPrefix(section, "markup.sanitizer."), "markup.sanitizer.1", "markup.asciidoc"))
	case "storage", "avatar", "repo-avatar", "repo-archive", "lfs", "packages", "actions":
		sections = append(sections, "attachment")
	}
	for _, section := range sections {
		if rules := exampleConfig().rules[optionName{section, key}]; rules != nil {
			return rules
		}
	}
	return nil
}

// checkDocumentedOptions finds options which have been added to the code but not to app.example.ini
func (p *iniConfigProvider) checkDocumentedOptions() {
	for k, declared := range p.options.Range {
		name := k.(optionName) //nolint:forcetypeassert // the map has only this type
		if declared == true && optionRulesOf(name[0], name[1]) == nil {
			PanicInDevOrTesting("%s is missing in app.example.ini", name)
		}
	}
}

// withDefaults sets the fields without a value to the defaults in these sections of app.example.ini.
// Only defaults which depend on the environment or on other options should be set in the code.
func withDefaults[T any](v T, sections ...string) T {
	for _, section := range sections {
		applyDefaults(reflect.ValueOf(&v).Elem(), section)
	}
	return v
}

func applyDefaults(val reflect.Value, section string) {
	section = util.IfZero(section, ini.DefaultSection)
	sec := exampleConfig().Section(section)
	for tpField, field := range val.Fields() {
		name := optionNameOf(tpField)
		switch {
		case name == "-" || !field.CanSet():
		case tpField.Anonymous && field.Kind() == reflect.Struct && tpField.Tag.Get("ini") == "":
			applyDefaults(field, section)
		case field.Kind() == reflect.Struct:
			applyDefaults(field, name)
		case sec != nil && field.IsZero():
			key := sec.Key(name)
			if key == nil || key.Value() == "" {
				continue
			}
			v, err := decodeConfigValue(field.Type(), key.Value(), key.Strings(util.IfZero(tpField.Tag.Get("delim"), ",")), optionRulesOf(section, name))
			if err != nil {
				panic(fmt.Sprintf("app.example.ini: [%s].%s %v", section, name, err))
			}
			field.Set(v)
		}
	}
}

func optionNameOf(field reflect.StructField) string {
	return util.IfZero(field.Tag.Get("ini"), strings.ToUpper(util.ToSnakeCase(field.Name)))
}
