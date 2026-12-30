// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
)

// the errors of the parse functions are shown after the name and the value of the option

func parseConfigBool(s string) (bool, error) {
	switch s {
	case "1", "t", "T", "true", "TRUE", "True", "YES", "yes", "Yes", "y", "ON", "on", "On":
		return true, nil
	case "0", "f", "F", "false", "FALSE", "False", "NO", "no", "No", "n", "OFF", "off", "Off":
		return false, nil
	}
	return false, errors.New("is not a valid bool")
}

func parseConfigInt(s string) (int64, error) {
	v, err := strconv.ParseInt(s, 0, 64)
	if err != nil {
		return 0, errors.New("is not a valid number")
	}
	return v, nil
}

// MapTo keeps the default of fields without a valid value, field tags: ini (option or section name, "-" skips), delim (of lists). The rules for the values are the annotations in app.example.ini
func (s *iniConfigSection) MapTo(v any) {
	s.mapToStruct(reflect.ValueOf(v).Elem(), true)
}

func (s *iniConfigSection) mapToStruct(val reflect.Value, exists bool) {
	type option struct {
		key   *iniConfigKey
		field reflect.Value
		tag   reflect.StructTag
		rules *optionRules
	}
	var options []option
	for tpField, field := range val.Fields() {
		name := optionNameOf(tpField)
		if name == "-" || !field.CanSet() {
			continue
		}
		if tpField.Anonymous && field.Kind() == reflect.Struct && tpField.Tag.Get("ini") == "" {
			s.mapToStruct(field, exists)
			continue
		}
		if field.Kind() == reflect.Struct {
			// the options of a missing section aren't inherited from its parent section
			sub := &iniConfigSection{cfg: s.cfg, name: name}
			sub.mapToStruct(field, s.cfg.ini.Section(name) != nil)
			continue
		}
		key := &iniConfigKey{sec: s, name: name}
		if _, err := decodeConfigValue(field.Type(), "", nil, nil); errors.Is(err, errUnsupportedType) {
			panic(fmt.Sprintf("[%s].%s: %v %s", s.name, name, err, field.Type())) // a mistake in the code, not in app.ini
		}
		rules := util.IfZero(optionRulesOf(s.name, name), &optionRules{})
		rules.makePathsAbs(field)
		def, hasDefault := formatConfigValue(field)
		s.cfg.registerOption(s.name, name, true)
		if hasDefault && key.String() == "" && field.Kind() != reflect.Slice {
			key.setReferenceDefault(def) // the options can refer to each other in any order
		}
		options = append(options, option{key, field, tpField.Tag, rules})
	}
	if !exists {
		return
	}
	for _, opt := range options {
		if opt.key.String() == "" {
			continue
		}
		var items []string
		if opt.field.Type() == reflect.TypeFor[[]string]() {
			items = opt.key.Strings(util.IfZero(opt.tag.Get("delim"), ","))
		}
		v, err := decodeConfigValue(opt.field.Type(), opt.key.String(), items, opt.rules)
		if err != nil {
			def, hasDefault := formatConfigValue(opt.field)
			opt.key.reportInvalid(err, def)
			if hasDefault {
				opt.key.setReferenceDefault(def)
			}
			continue
		}
		opt.field.Set(v)
		opt.rules.makePathsAbs(opt.field)
	}
}

var errUnsupportedType = errors.New("unsupported type")

func isOptionalType(tp reflect.Type) bool {
	return tp.Kind() == reflect.Slice && tp.PkgPath() == reflect.TypeFor[optional.Option[int]]().PkgPath()
}

// formatConfigValue returns false if there is no default value
func formatConfigValue(field reflect.Value) (string, bool) {
	if isOptionalType(field.Type()) {
		if field.Len() == 0 {
			return "", false
		}
		field = field.Index(0)
	}
	if field.Type() == reflect.TypeFor[[]string]() {
		return strings.Join(field.Interface().([]string), ","), true //nolint:forcetypeassert // checked above
	}
	if d, ok := reflect.TypeAssert[time.Duration](field); ok {
		str := d.String()
		if strings.HasSuffix(str, "m0s") {
			str = strings.TrimSuffix(str, "0s")
		}
		if strings.HasSuffix(str, "h0m") {
			str = strings.TrimSuffix(str, "0m")
		}
		return str, true
	}
	return fmt.Sprint(field.Interface()), true
}

func decodeConfigValue(tp reflect.Type, str string, items []string, rules *optionRules) (reflect.Value, error) {
	val := reflect.New(tp).Elem()
	rules = util.IfZero(rules, &optionRules{})
	if isOptionalType(tp) {
		elem, err := decodeConfigValue(tp.Elem(), str, items, rules)
		return reflect.Append(val, elem), err
	}
	if tp == reflect.TypeFor[time.Duration]() {
		_, errNumber := strconv.ParseInt(str, 10, 64)
		if errNumber == nil {
			str += "s"
		}
		d, err := time.ParseDuration(str)
		if err != nil {
			return val, errors.New("is not a valid duration")
		}
		// for compatibility, a negative number without unit is always valid
		isCompatible := d < 0 && errNumber == nil
		if len(rules.validation) == 0 && d <= 0 && !isCompatible {
			return val, errors.New("is not a positive duration")
		} else if !rules.isValidNumber(int64(d)) && !isCompatible {
			return val, rules.validationError()
		}
		val.SetInt(int64(d))
		return val, nil
	}
	if tp == reflect.TypeFor[log.Level]() {
		level, ok := log.ParseLevel(str)
		if !ok {
			return val, errors.New("is not a valid log level")
		}
		val.Set(reflect.ValueOf(level))
		return val, nil
	}
	switch tp.Kind() {
	case reflect.String:
		if len(rules.enum) > 0 && !slices.Contains(rules.enum, str) {
			return val, fmt.Errorf("is not one of %q", rules.enum)
		}
		if slices.Contains(rules.validation, "url") {
			if _, err := url.Parse(str); err != nil {
				return val, errNotURL
			}
		}
		val.SetString(str)
	case reflect.Bool:
		v, err := parseConfigBool(str)
		if err != nil {
			return val, err
		}
		val.SetBool(v)
	case reflect.Int, reflect.Int64:
		if slices.Contains(rules.validation, "size") && !slices.Contains(rules.validation, str) {
			v, err := util.ParseByteSize(str)
			if err != nil || v > math.MaxInt64 {
				return val, errors.New("is not a valid size")
			}
			val.SetInt(int64(v))
			break
		}
		v, err := parseConfigInt(str)
		if err != nil {
			return val, err
		}
		if !rules.isValidNumber(v) {
			return val, rules.validationError()
		}
		val.SetInt(v)
	case reflect.Uint32:
		v, err := strconv.ParseUint(str, 0, 32)
		if err != nil {
			return val, errors.New("is not a valid number")
		}
		val.SetUint(v)
	case reflect.Float64:
		v, err := strconv.ParseFloat(str, 64)
		if err != nil {
			return val, errors.New("is not a valid number")
		}
		val.SetFloat(v)
	default:
		if tp != reflect.TypeFor[[]string]() {
			return val, errUnsupportedType
		}
		val.Set(reflect.ValueOf(items))
	}
	return val, nil
}
