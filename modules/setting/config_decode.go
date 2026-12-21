// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gitea.dev/modules/util"
)

func parseConfigBool(s string) (bool, error) {
	switch s {
	case "1", "t", "T", "true", "TRUE", "True", "YES", "yes", "Yes", "y", "ON", "on", "On":
		return true, nil
	case "0", "f", "F", "false", "FALSE", "False", "NO", "no", "No", "n", "OFF", "off", "Off":
		return false, nil
	}
	return false, fmt.Errorf("%q is not a valid bool", s)
}

func parseConfigInt(s string) (int64, error) {
	return strconv.ParseInt(s, 0, 64)
}

// parseConfigDuration reads a number without unit as seconds
func parseConfigDuration(s string) (time.Duration, error) {
	if seconds, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Duration(seconds) * time.Second, nil
	}
	return time.ParseDuration(s)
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

// MapTo sets the fields of a struct to the values of the section. Fields without a valid value keep their current value.
func (s *iniConfigSection) MapTo(v any) error {
	return s.mapToStruct(reflect.ValueOf(v).Elem())
}

func (s *iniConfigSection) mapToStruct(val reflect.Value) error {
	for tpField, field := range val.Fields() {
		name := util.IfZero(tpField.Tag.Get("ini"), configKeyName(tpField.Name))
		if name == "-" || !field.CanSet() {
			continue
		}
		if field.Kind() == reflect.Struct {
			if s.ini.Section(name) != nil { // the name of a struct is the name of its section
				if err := (&iniConfigSection{ini: s.ini, reported: s.reported, name: name}).mapToStruct(field); err != nil {
					return err
				}
			}
			continue
		}
		key := &iniConfigKey{sec: s, name: name}
		if s.HasKey(name) {
			used, err := setConfigField(field, key, util.IfZero(tpField.Tag.Get("delim"), ","))
			if err != nil {
				return fmt.Errorf("[%s].%s: %w", s.name, name, err)
			} else if used {
				continue
			}
			key.reportInvalid("can't be used as "+field.Type().String(), field.Interface())
		}
		if field.Kind() != reflect.Slice && field.Kind() != reflect.Pointer {
			key.setReferenceDefault(fmt.Sprint(field.Interface()))
		}
	}
	return nil
}

// setConfigField returns false if the value isn't usable
func setConfigField(field reflect.Value, key ConfigKey, delim string) (used bool, err error) {
	str := key.String()
	if field.Type() == reflect.TypeFor[time.Duration]() {
		d, err := parseConfigDuration(str)
		_, errNumber := strconv.ParseInt(str, 10, 64)
		if err != nil || d == 0 || d < 0 && errNumber != nil { // for compatibility, 0 and negative values with unit keep the default
			return false, nil
		}
		field.SetInt(int64(d))
		return true, nil
	}
	switch field.Kind() {
	case reflect.String:
		if str == "" {
			return false, nil
		}
		field.SetString(str)
	case reflect.Bool:
		v, err := parseConfigBool(str)
		if err != nil {
			return false, nil
		}
		field.SetBool(v)
	case reflect.Int, reflect.Int64:
		v, err := parseConfigInt(str)
		if err != nil {
			return false, nil
		}
		field.SetInt(v)
	case reflect.Uint32:
		v, err := strconv.ParseUint(str, 0, 32)
		if err != nil {
			return false, nil
		}
		field.SetUint(v)
	case reflect.Float64:
		v, err := strconv.ParseFloat(str, 64)
		if err != nil {
			return false, nil
		}
		field.SetFloat(v)
	case reflect.Slice:
		if field.Type().Elem().Kind() != reflect.String {
			return false, fmt.Errorf("unsupported type %s", field.Type())
		}
		v := key.Strings(delim)
		if len(v) == 0 {
			return false, nil
		}
		field.Set(reflect.ValueOf(v).Convert(field.Type()))
	default:
		return false, fmt.Errorf("unsupported type %s", field.Type())
	}
	return true, nil
}
