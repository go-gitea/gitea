// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"gopkg.in/ini.v1" //nolint:depguard // wrapper for this package
)

type ConfigKey interface {
	internal()

	Name() string
	Value() string
	SetValue(v string)

	String() string
	Strings(delim string) []string
	Bool() (bool, error)

	// FIXME: ini package's MustXxx functions write the default value into the config if the key didn't exist, don't depend on it

	In(defaultVal string, candidates []string) string

	MustString(defaultVal string) string
	MustBool(defaultVal ...bool) bool
	MustInt(defaultVal ...int) int
	MustInt64(defaultVal ...int64) int64
	MustDuration(defaultVal ...time.Duration) time.Duration
}

type ConfigSection interface {
	Name() string
	MapTo(any) error
	HasKey(key string) bool
	NewKey(name, value string) (ConfigKey, error)
	Key(key string) ConfigKey
	DeleteKey(key string)
	Keys() []ConfigKey
	ChildSections() []ConfigSection
}

// ConfigProvider represents a config provider
type ConfigProvider interface {
	Section(section string) ConfigSection
	Sections() []ConfigSection
	NewSection(name string) (ConfigSection, error)
	GetSection(name string) (ConfigSection, error)
	DeleteSection(name string)
	Save() error
	SaveTo(filename string) error

	DisableSaving()
	PrepareSaving() (ConfigProvider, error)
	IsLoadedFromEmpty() bool
}

type iniConfigProvider struct {
	file string
	ini  *ini.File

	disableSaving   bool // disable the "Save" method because the config options could be polluted
	loadedFromEmpty bool // whether the file has not existed previously
}

type iniConfigSection struct {
	ini *ini.File
	sec *ini.Section
}

type iniConfigKey struct {
	key *ini.Key
}

func (k *iniConfigKey) internal() {}

func (k *iniConfigKey) Name() string { return k.key.Name() }

func (k *iniConfigKey) Value() string { return k.key.Value() }

func (k *iniConfigKey) SetValue(v string) { k.key.SetValue(v) }

func (k *iniConfigKey) String() string { return k.key.String() }

func (k *iniConfigKey) Strings(delim string) []string { return k.key.Strings(delim) }

func (k *iniConfigKey) Bool() (bool, error) { return k.key.Bool() }

func (k *iniConfigKey) MustString(defaultVal string) string { return k.key.MustString(defaultVal) }

func (k *iniConfigKey) MustBool(defaultVal ...bool) bool { return k.key.MustBool(defaultVal...) }

func (k *iniConfigKey) MustInt(defaultVal ...int) int { return k.key.MustInt(defaultVal...) }

func (k *iniConfigKey) MustInt64(defaultVal ...int64) int64 { return k.key.MustInt64(defaultVal...) }

func (k *iniConfigKey) In(defaultVal string, candidates []string) string {
	return k.key.In(defaultVal, candidates)
}

func (k *iniConfigKey) MustDuration(defaultVal ...time.Duration) time.Duration {
	s := k.String()
	v, err := strconv.ParseInt(s, 10, 64)
	if err == nil {
		d := time.Duration(v) * time.Second
		k.key.SetValue(d.String())
		return d
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		d = util.OptionalArg(defaultVal)
	}
	k.key.SetValue(d.String())
	return d
}

var (
	_ ConfigProvider = (*iniConfigProvider)(nil)
	_ ConfigSection  = (*iniConfigSection)(nil)
	_ ConfigKey      = (*iniConfigKey)(nil)
)

// ConfigSectionKey only searches the keys in the given section, but it is O(n).
// ini package has a special behavior:  with "[sec] a=1" and an empty "[sec.sub]",
// then in "[sec.sub]", Key()/HasKey() can always see "a=1" because it always tries parent sections.
// It returns nil if the key doesn't exist.
func ConfigSectionKey(sec ConfigSection, key string) ConfigKey {
	if sec == nil {
		return nil
	}
	for _, k := range sec.Keys() {
		if k.Name() == key {
			return k
		}
	}
	return nil
}

func ConfigSectionKeyString(sec ConfigSection, key string, def ...string) string {
	k := ConfigSectionKey(sec, key)
	if k != nil && k.String() != "" {
		return k.String()
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

func ConfigSectionKeyBool(sec ConfigSection, key string, def ...bool) bool {
	k := ConfigSectionKey(sec, key)
	if k != nil && k.String() != "" {
		b, _ := strconv.ParseBool(k.String())
		return b
	}
	if len(def) > 0 {
		return def[0]
	}
	return false
}

// ConfigInheritedKey works like ini.Section.Key(), but it always returns a new key instance, it is O(n) because NewKey is O(n)
// and the returned key is safe to be used with "MustXxx", it doesn't change the parent's values.
// Otherwise, ini.Section.Key().MustXxx would pollute the parent section's keys.
// It never returns nil.
func ConfigInheritedKey(sec ConfigSection, key string) ConfigKey {
	k := sec.Key(key)
	if k != nil && k.String() != "" {
		newKey, _ := sec.NewKey(k.Name(), k.String())
		return newKey
	}
	newKey, _ := sec.NewKey(key, "")
	return newKey
}

func ConfigInheritedKeyString(sec ConfigSection, key string, def ...string) string {
	k := sec.Key(key)
	if k != nil && k.String() != "" {
		return k.String()
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

// setKeyDefault sets the value of a missing or empty key, for options which are also read later through a subsection or another loader
func setKeyDefault(sec ConfigSection, key, def string) {
	if k := sec.Key(key); k.String() == "" {
		k.SetValue(def)
	}
}

func (s *iniConfigSection) Name() string {
	return s.sec.Name()
}

func (s *iniConfigSection) MapTo(v any) error {
	if err := s.sec.MapTo(v); err != nil {
		return err
	}
	fixBareDurations(s.ini, s.sec, reflect.ValueOf(v).Elem())
	return nil
}

// fixBareDurations makes MapTo read a duration without unit as seconds like MustDuration does, ini.v1 reads it as nanoseconds
func fixBareDurations(file *ini.File, sec *ini.Section, val reflect.Value) {
	for tpField, field := range val.Fields() {
		name, _, _ := strings.Cut(tpField.Tag.Get("ini"), ",")
		if name == "-" || !field.CanSet() {
			continue
		}
		name = util.IfZero(name, file.NameMapper(tpField.Name))
		if field.Kind() == reflect.Struct {
			if fieldSec, err := file.GetSection(name); err == nil {
				fixBareDurations(file, fieldSec, field)
			}
			continue
		}
		if field.Type() != reflect.TypeFor[time.Duration]() || !sec.HasKey(name) {
			continue
		}
		if seconds, err := sec.Key(name).Int64(); err == nil && seconds != 0 { // ini.v1 keeps the default for 0
			field.SetInt(int64(time.Duration(seconds) * time.Second))
		}
	}
}

func (s *iniConfigSection) HasKey(key string) bool {
	return s.sec.HasKey(key)
}

func (s *iniConfigSection) NewKey(name, value string) (ConfigKey, error) {
	k, err := s.sec.NewKey(name, value)
	if err != nil {
		return nil, err
	}
	return &iniConfigKey{k}, nil
}

func (s *iniConfigSection) Key(key string) ConfigKey {
	return &iniConfigKey{s.sec.Key(key)}
}

func (s *iniConfigSection) Keys() (keys []ConfigKey) {
	for _, k := range s.sec.Keys() {
		keys = append(keys, &iniConfigKey{k})
	}
	return keys
}

func (s *iniConfigSection) DeleteKey(key string) {
	s.sec.DeleteKey(key)
}

func (s *iniConfigSection) ChildSections() (sections []ConfigSection) {
	for _, child := range s.sec.ChildSections() {
		sections = append(sections, &iniConfigSection{ini: s.ini, sec: child})
	}
	return sections
}

func configProviderLoadOptions() ini.LoadOptions {
	return ini.LoadOptions{
		KeyValueDelimiterOnWrite: " = ",
		IgnoreContinuation:       true,
	}
}

// NewConfigProviderFromData this function is mainly for testing purpose
func NewConfigProviderFromData(configContent string) (ConfigProvider, error) {
	cfg, err := ini.LoadSources(configProviderLoadOptions(), strings.NewReader(configContent))
	if err != nil {
		return nil, err
	}
	cfg.NameMapper = ini.SnackCase
	return &iniConfigProvider{
		ini:             cfg,
		loadedFromEmpty: true,
	}, nil
}

// NewConfigProviderFromFile load configuration from file.
// NOTE: do not print any log except error.
func NewConfigProviderFromFile(file string) (ConfigProvider, error) {
	cfg := ini.Empty(configProviderLoadOptions())
	loadedFromEmpty := true

	if file != "" {
		isExist, err := util.IsExist(file)
		if err != nil {
			return nil, fmt.Errorf("unable to check if %q exists: %v", file, err)
		}
		if isExist {
			if err = cfg.Append(file); err != nil {
				return nil, fmt.Errorf("failed to load config file %q: %v", file, err)
			}
			loadedFromEmpty = false
		}
	}

	cfg.NameMapper = ini.SnackCase
	return &iniConfigProvider{
		file:            file,
		ini:             cfg,
		loadedFromEmpty: loadedFromEmpty,
	}, nil
}

func (p *iniConfigProvider) Section(section string) ConfigSection {
	return &iniConfigSection{ini: p.ini, sec: p.ini.Section(section)}
}

func (p *iniConfigProvider) Sections() (sections []ConfigSection) {
	for _, s := range p.ini.Sections() {
		sections = append(sections, &iniConfigSection{ini: p.ini, sec: s})
	}
	return sections
}

func (p *iniConfigProvider) NewSection(name string) (ConfigSection, error) {
	sec, err := p.ini.NewSection(name)
	if err != nil {
		return nil, err
	}
	return &iniConfigSection{ini: p.ini, sec: sec}, nil
}

func (p *iniConfigProvider) GetSection(name string) (ConfigSection, error) {
	sec, err := p.ini.GetSection(name)
	if err != nil {
		return nil, err
	}
	return &iniConfigSection{ini: p.ini, sec: sec}, nil
}

func (p *iniConfigProvider) DeleteSection(name string) {
	p.ini.DeleteSection(name)
}

var errDisableSaving = errors.New("this config can't be saved, developers should prepare a new config to save")

// Save saves the content into file
func (p *iniConfigProvider) Save() error {
	if p.disableSaving {
		return errDisableSaving
	}
	filename := p.file
	if filename == "" {
		return errors.New("config file path must not be empty")
	}
	if p.loadedFromEmpty {
		if err := os.MkdirAll(filepath.Dir(filename), os.ModePerm); err != nil {
			return fmt.Errorf("failed to create %q: %v", filename, err)
		}
	}
	if err := p.ini.SaveTo(filename); err != nil {
		return fmt.Errorf("failed to save %q: %v", filename, err)
	}

	// Change permissions to be more restrictive
	fi, err := os.Stat(filename)
	if err != nil {
		return fmt.Errorf("failed to determine current conf file permissions: %v", err)
	}

	if fi.Mode().Perm() > 0o600 {
		if err = os.Chmod(filename, 0o600); err != nil {
			log.Warn("Failed changing conf file permissions to -rw-------. Consider changing them manually.")
		}
	}
	return nil
}

func (p *iniConfigProvider) SaveTo(filename string) error {
	if p.disableSaving {
		return errDisableSaving
	}
	return p.ini.SaveTo(filename)
}

// DisableSaving disables the saving function, use PrepareSaving to get clear config options.
func (p *iniConfigProvider) DisableSaving() {
	p.disableSaving = true
}

// PrepareSaving loads the ini from file again to get clear config options.
// Otherwise, the "MustXxx" calls would have polluted the current config provider,
// it makes the "Save" outputs a lot of garbage options
// After the INI package gets refactored, no "MustXxx" pollution, this workaround can be dropped.
func (p *iniConfigProvider) PrepareSaving() (ConfigProvider, error) {
	if p.file == "" {
		return nil, errors.New("no config file to save")
	}
	return NewConfigProviderFromFile(p.file)
}

func (p *iniConfigProvider) IsLoadedFromEmpty() bool {
	return p.loadedFromEmpty
}

func mustMapSetting(rootCfg ConfigProvider, sectionName string, setting any) {
	if err := rootCfg.Section(sectionName).MapTo(setting); err != nil {
		log.Fatal("Failed to map %s settings: %v", sectionName, err)
	}
}

// StartupProblems contains the messages for various startup problems, including: setting option, file/folder, etc
var StartupProblems []string

func LogStartupProblem(skip int, level log.Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Log(skip+1, level, "%s", msg)
	StartupProblems = append(StartupProblems, msg)
}

func deprecatedSetting(rootCfg ConfigProvider, oldSection, oldKey, newSection, newKey string) {
	if rootCfg.Section(oldSection).HasKey(oldKey) {
		LogStartupProblem(1, log.ERROR, "Deprecation: config option `[%s].%s` present, please use `[%s].%s` instead", oldSection, oldKey, newSection, newKey)
	}
}

// deprecatedSettingDB adds a hint that the option has been moved to the database, app.ini is only its fallback
func deprecatedSettingDB(rootCfg ConfigProvider, oldSection, oldKey string) {
	if rootCfg.Section(oldSection).HasKey(oldKey) {
		LogStartupProblem(1, log.ERROR, "Deprecation: config option `[%s].%s` present but it only takes effect until the option is saved in admin panel -> config setting", oldSection, oldKey)
	}
}

// removedSection warns that a whole config section no longer has any effect
func removedSection(rootCfg ConfigProvider, section, reason string) {
	if _, err := rootCfg.GetSection(section); err == nil { // also catches a section whose keys are all commented out
		LogStartupProblem(1, log.ERROR, "Removed: config section `[%s]` present but it won't take effect because %s, please remove it from app.ini", section, reason)
	}
}

func init() {
	ini.PrettyFormat = false
}
