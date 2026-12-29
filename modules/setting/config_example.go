// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"gitea.dev/custom/conf"
	"gitea.dev/modules/ini" //nolint:depguard // wrapper for this package
	"gitea.dev/modules/util"
)

// an option in app.example.ini is commented by one semicolon, documentation and samples by more, or by a semicolon and a space
var exampleOptionPattern = regexp.MustCompile(`(?m)^;(\[|[A-Za-z][\w.-]* *=)`)

var exampleConfig = sync.OnceValue(func() *ini.File {
	cfg, err := ini.Parse(exampleOptionPattern.ReplaceAllString(conf.ExampleINI, "$1"))
	if err != nil {
		panic(fmt.Sprintf("app.example.ini is invalid: %v", err))
	}
	return cfg
})

// withDefaults sets the fields without a value to the defaults in these sections of app.example.ini.
// Only defaults which can't be constants, like paths, should be set in the code.
func withDefaults[T any](v T, sections ...string) T {
	for _, section := range sections {
		applyDefaults(reflect.ValueOf(&v).Elem(), section)
	}
	return v
}

func applyDefaults(val reflect.Value, section string) {
	sec := exampleConfig().Section(util.IfZero(section, ini.DefaultSection))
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
			v, err := decodeConfigValue(field.Type(), key.Value(), key.Strings(util.IfZero(tpField.Tag.Get("delim"), ",")), tpField.Tag)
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
