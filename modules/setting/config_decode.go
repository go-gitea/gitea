// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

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

// parseConfigDuration reads a number without unit as seconds
func parseConfigDuration(s string) (time.Duration, error) {
	if seconds, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Duration(seconds) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, errors.New("is not a valid duration")
	}
	return d, nil
}

// configKeyName is the option name of a struct field without "ini" tag: MaxFiles => MAX_FILES
func configKeyName(fieldName string) string {
	var sb strings.Builder
	for i, r := range fieldName {
		if i > 0 && unicode.IsUpper(r) {
			sb.WriteByte('_')
		}
		sb.WriteRune(unicode.ToUpper(r))
	}
	return sb.String()
}

// MapTo sets the fields of a struct to the values of the section. Fields without a valid value keep their current value,
// which is the default value of the option. The fields of embedded
// structs belong to the same section. These field tags are supported:
//   - ini: name of the option, or name of the section if the field is a struct, "-" skips the field
//   - delim: separator of a list, "," by default
//   - enum: comma separated list of the valid values
//   - type:"bytes": the number is a size like "10 MiB"
//   - zero:"allowed": durations which are not positive are valid, otherwise they are replaced by the default value
func (s *iniConfigSection) MapTo(v any) error {
	return s.mapToStruct(reflect.ValueOf(v).Elem(), true)
}

func (s *iniConfigSection) mapToStruct(val reflect.Value, exists bool) error {
	type option struct {
		key   *iniConfigKey
		field reflect.Value
		tag   reflect.StructTag
	}
	var options []option
	for tpField, field := range val.Fields() {
		name := util.IfZero(tpField.Tag.Get("ini"), configKeyName(tpField.Name))
		if name == "-" || !field.CanSet() {
			continue
		}
		if tpField.Anonymous && field.Kind() == reflect.Struct && tpField.Tag.Get("ini") == "" {
			if err := s.mapToStruct(field, exists); err != nil {
				return err
			}
			continue
		}
		if field.Kind() == reflect.Struct {
			// the options of a missing section aren't inherited from its parent section
			sub := &iniConfigSection{cfg: s.cfg, name: name}
			if err := sub.mapToStruct(field, s.cfg.ini.Section(name) != nil); err != nil {
				return err
			}
			continue
		}
		key := &iniConfigKey{sec: s, name: name}
		if _, err := decodeConfigValue(field.Type(), "", nil, ""); errors.Is(err, errUnsupportedType) {
			return fmt.Errorf("[%s].%s: %w %s", s.name, name, err, field.Type())
		}
		def, hasDefault := formatConfigValue(field)
		s.cfg.registerOption(s.name, name, def, hasDefault)
		if hasDefault && key.String() == "" && field.Kind() != reflect.Slice {
			key.setReferenceDefault(def) // the options can refer to each other in any order
		}
		options = append(options, option{key, field, tpField.Tag})
	}
	if !exists {
		return nil
	}
	for _, opt := range options {
		if opt.key.String() == "" {
			continue
		}
		var items []string
		if opt.field.Type() == reflect.TypeFor[[]string]() {
			items = opt.key.Strings(util.IfZero(opt.tag.Get("delim"), ","))
		}
		v, err := decodeConfigValue(opt.field.Type(), opt.key.String(), items, opt.tag)
		if err != nil {
			def, hasDefault := formatConfigValue(opt.field)
			opt.key.reportInvalid(err.Error(), def)
			if hasDefault {
				opt.key.setReferenceDefault(def)
			}
			continue
		}
		opt.field.Set(v)
	}
	return nil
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
	return fmt.Sprint(field.Interface()), true
}

func decodeConfigValue(tp reflect.Type, str string, items []string, tag reflect.StructTag) (reflect.Value, error) {
	val := reflect.New(tp).Elem()
	if isOptionalType(tp) {
		elem, err := decodeConfigValue(tp.Elem(), str, items, tag)
		return reflect.Append(val, elem), err
	}
	if tp == reflect.TypeFor[time.Duration]() {
		d, err := parseConfigDuration(str)
		if err != nil {
			return val, err
		}
		_, errNumber := strconv.ParseInt(str, 10, 64)
		// for compatibility, a negative number without unit is always valid
		if tag.Get("zero") != "allowed" && (d == 0 || d < 0 && errNumber != nil) {
			return val, errors.New("is not a positive duration")
		}
		val.SetInt(int64(d))
		return val, nil
	}
	switch tp.Kind() {
	case reflect.String:
		if enum := tag.Get("enum"); enum != "" && !slices.Contains(strings.Split(enum, ","), str) {
			return val, fmt.Errorf("is not one of %q", strings.Split(enum, ","))
		}
		val.SetString(str)
	case reflect.Bool:
		v, err := parseConfigBool(str)
		if err != nil {
			return val, err
		}
		val.SetBool(v)
	case reflect.Int, reflect.Int64:
		if tag.Get("type") == "bytes" && str != "-1" {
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
