// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitea.dev/modules/ini" //nolint:depguard // wrapper for this package
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

type ConfigKey interface {
	internal()

	Name() string
	Value() string
	SetValue(v string)

	String() string
	Strings(delim string) []string
	Bool() (bool, error)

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
	OwnKey(key string) ConfigKey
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
	SetDryRun()
	IsLoadedFromEmpty() bool
}

type iniConfigProvider struct {
	file string
	ini  *ini.File

	disableSaving   bool     // disable the "Save" method because the config options could be polluted
	dryRun          bool     // saving succeeds but doesn't write the file
	loadedFromEmpty bool     // whether the file has not existed previously
	reported        sync.Map // names of the options which have been reported as invalid
	options         sync.Map // [2]string{section, key} => default value (string or nil) of the options Gitea knows
}

// iniConfigSection doesn't need to exist in the file, it is created by the first write
type iniConfigSection struct {
	cfg  *iniConfigProvider
	name string
}

type iniConfigKey struct {
	sec  *iniConfigSection
	name string
}

func (k *iniConfigKey) internal() {}

func (k *iniConfigKey) find() *ini.Key { return k.sec.cfg.ini.Lookup(k.sec.name, k.name) }

func (k *iniConfigKey) Name() string { return k.name }

func (k *iniConfigKey) Value() string {
	if key := k.find(); key != nil {
		return key.Value()
	}
	return ""
}

func (k *iniConfigKey) SetValue(v string) {
	if _, err := k.sec.NewKey(k.name, v); err != nil {
		log.Error("Unable to set config option [%s].%s: %v", k.sec.name, k.name, err)
	}
}

func (k *iniConfigKey) String() string {
	if key := k.find(); key != nil {
		return key.String()
	}
	return ""
}

func (k *iniConfigKey) Strings(delim string) []string {
	if key := k.find(); key != nil {
		return key.Strings(delim)
	}
	return []string{}
}

func (k *iniConfigKey) Bool() (bool, error) { return parseConfigBool(k.String()) }

func (k *iniConfigKey) MustString(defaultVal string) string {
	return mustParse(k, func(s string) (string, error) { return s, util.Iif(s == "", errEmptyValue, nil) }, []string{defaultVal})
}

func (k *iniConfigKey) MustBool(defaultVal ...bool) bool {
	return mustParse(k, parseConfigBool, defaultVal)
}

func (k *iniConfigKey) MustInt(defaultVal ...int) int {
	return mustParse(k, func(s string) (int, error) {
		v, err := parseConfigInt(s)
		return int(v), err
	}, defaultVal)
}

func (k *iniConfigKey) MustInt64(defaultVal ...int64) int64 {
	return mustParse(k, parseConfigInt, defaultVal)
}

func (k *iniConfigKey) MustDuration(defaultVal ...time.Duration) time.Duration {
	return mustParse(k, parseConfigDuration, defaultVal)
}

func (k *iniConfigKey) In(defaultVal string, candidates []string) string {
	val := k.String()
	if slices.Contains(candidates, val) {
		return val
	}
	k.reportInvalid(fmt.Sprintf("is not one of %q", candidates), defaultVal)
	return defaultVal
}

var errEmptyValue = errors.New("empty value")

// mustParse returns the default value if the key has no valid value, references to the key use the default value, too
func mustParse[T any](k *iniConfigKey, parse func(string) (T, error), defaultVal []T) T {
	val, err := parse(k.String())
	if err == nil {
		return val
	}
	val = util.OptionalArg(defaultVal)
	k.reportInvalid(err.Error(), val)
	if len(defaultVal) > 0 {
		k.setReferenceDefault(fmt.Sprint(val))
	}
	return val
}

// reportInvalid reports each option only once, some are read multiple times or by multiple subsections
func (k *iniConfigKey) reportInvalid(reason string, usedValue any) {
	key := k.find()
	if key == nil || key.String() == "" {
		return
	}
	name := fmt.Sprintf("[%s].%s", key.Section().Name(), key.Name())
	if _, reported := k.sec.cfg.reported.LoadOrStore(name, true); !reported {
		LogStartupProblem(1, log.ERROR, "Invalid config option `%s`: %q %s, using %q instead", name, key.String(), reason, fmt.Sprint(usedValue))
	}
}

func (k *iniConfigKey) setReferenceDefault(val string) {
	section := k.sec.name
	if key := k.find(); key != nil {
		section = key.Section().Name()
	}
	k.sec.cfg.ini.SetReferenceDefault(section, k.name, val)
}

var (
	_ ConfigProvider = (*iniConfigProvider)(nil)
	_ ConfigSection  = (*iniConfigSection)(nil)
	_ ConfigKey      = (*iniConfigKey)(nil)
)

// ConfigSectionKey only searches the keys in the given section.
// ini package has a special behavior:  with "[sec] a=1" and an empty "[sec.sub]",
// then in "[sec.sub]", Key()/HasKey() can always see "a=1" because it always tries parent sections.
// It returns nil if the key doesn't exist.
func ConfigSectionKey(sec ConfigSection, key string) ConfigKey {
	if sec == nil {
		return nil
	}
	return sec.OwnKey(key)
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
	return s.name
}

func (s *iniConfigSection) HasKey(key string) bool {
	s.cfg.registerOption(s.name, key, "", false)
	return s.cfg.ini.Lookup(s.name, key) != nil
}

func (s *iniConfigSection) NewKey(name, value string) (ConfigKey, error) {
	sec, err := s.cfg.ini.AddSection(s.name)
	if err != nil {
		return nil, err
	}
	if err := sec.SetKey(name, value); err != nil {
		return nil, err
	}
	return s.Key(name), nil
}

func (s *iniConfigSection) Key(key string) ConfigKey {
	s.cfg.registerOption(s.name, key, "", false)
	return &iniConfigKey{sec: s, name: key}
}

// OwnKey returns nil if the key isn't in this section, parent sections are ignored
func (s *iniConfigSection) OwnKey(key string) ConfigKey {
	s.cfg.registerOption(s.name, key, "", false)
	if sec := s.cfg.ini.Section(s.name); sec != nil && sec.Key(key) != nil {
		return s.Key(key)
	}
	return nil
}

// Keys returns the keys of the section, any key is valid in a section which is read this way
func (s *iniConfigSection) Keys() (keys []ConfigKey) {
	if sec := s.cfg.ini.Section(s.name); sec != nil {
		for _, k := range sec.Keys() {
			keys = append(keys, s.Key(k.Name()))
		}
	}
	return keys
}

func (s *iniConfigSection) DeleteKey(key string) {
	if sec := s.cfg.ini.Section(s.name); sec != nil {
		sec.DeleteKey(key)
	}
}

func (s *iniConfigSection) ChildSections() (sections []ConfigSection) {
	for _, sec := range s.cfg.ini.Sections() {
		if strings.HasPrefix(sec.Name(), s.name+".") {
			sections = append(sections, &iniConfigSection{cfg: s.cfg, name: sec.Name()})
		}
	}
	return sections
}

// NewConfigProviderFromData this function is mainly for testing purpose
func NewConfigProviderFromData(configContent string) (ConfigProvider, error) {
	cfg, err := parseConfig(configContent)
	if err != nil {
		return nil, err
	}
	return &iniConfigProvider{ini: cfg, loadedFromEmpty: true}, nil
}

func parseConfig(content string) (*ini.File, error) {
	cfg, err := ini.Parse(content)
	if err != nil {
		return nil, err
	}
	for _, sec := range cfg.Sections() {
		for _, key := range sec.Keys() {
			if _, err := key.Expand(); err != nil {
				return nil, fmt.Errorf("line %d: %w", key.Line(), err)
			}
		}
	}
	return cfg, nil
}

// NewConfigProviderFromFile load configuration from file.
// NOTE: do not print any log except error.
func NewConfigProviderFromFile(file string) (ConfigProvider, error) {
	var content []byte
	loadedFromEmpty := true
	if file != "" {
		var err error
		content, err = os.ReadFile(file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("failed to load config file %q: %w", file, err)
		}
		loadedFromEmpty = err != nil
	}
	cfg, err := parseConfig(string(content))
	if err != nil {
		return nil, fmt.Errorf("failed to load config file %q: %w", file, err)
	}
	return &iniConfigProvider{file: file, ini: cfg, loadedFromEmpty: loadedFromEmpty}, nil
}

func (p *iniConfigProvider) Section(section string) ConfigSection {
	return &iniConfigSection{cfg: p, name: util.IfZero(section, ini.DefaultSection)}
}

func (p *iniConfigProvider) Sections() (sections []ConfigSection) {
	for _, s := range p.ini.Sections() {
		sections = append(sections, p.Section(s.Name()))
	}
	return sections
}

func (p *iniConfigProvider) NewSection(name string) (ConfigSection, error) {
	if _, err := p.ini.AddSection(name); err != nil {
		return nil, err
	}
	return p.Section(name), nil
}

func (p *iniConfigProvider) GetSection(name string) (ConfigSection, error) {
	if p.ini.Section(name) == nil {
		return nil, fmt.Errorf("section %q does not exist", name)
	}
	return p.Section(name), nil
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
	if p.dryRun {
		return nil
	}
	if p.loadedFromEmpty {
		if err := os.MkdirAll(filepath.Dir(filename), os.ModePerm); err != nil {
			return fmt.Errorf("failed to create %q: %v", filename, err)
		}
	}
	if err := p.writeFile(filename); err != nil {
		return fmt.Errorf("failed to save %q: %w", filename, err)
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
	return p.writeFile(filename)
}

func (p *iniConfigProvider) writeFile(filename string) error {
	content, err := p.ini.Encode()
	if err != nil {
		return err
	}
	return os.WriteFile(filename, []byte(content), 0o666)
}

// DisableSaving disables the saving function, use PrepareSaving to get clear config options.
func (p *iniConfigProvider) DisableSaving() {
	p.disableSaving = true
}

// PrepareSaving loads the ini from file again to get clear config options.
// Otherwise, the values which are set while loading the settings (e.g. by applyDeprecatedKeys) would be saved, too.
func (p *iniConfigProvider) PrepareSaving() (ConfigProvider, error) {
	if p.file == "" {
		return nil, errors.New("no config file to save")
	}
	cfg, err := NewConfigProviderFromFile(p.file)
	if err == nil && p.dryRun {
		cfg.SetDryRun()
	}
	return cfg, err
}

// SetDryRun prevents that loading the settings writes generated secrets into the file
func (p *iniConfigProvider) SetDryRun() {
	p.dryRun = true
}

func (p *iniConfigProvider) IsLoadedFromEmpty() bool {
	return p.loadedFromEmpty
}

// checkCutOffValues reports values like "PASSWD = ab#cd", the value itself might be a secret
func (p *iniConfigProvider) checkCutOffValues() {
	for _, sec := range p.ini.Sections() {
		for _, key := range sec.Keys() {
			if key.IsCutOff() {
				LogStartupProblem(1, log.WARN, "The value of config option `[%s].%s` ends before the \"#\" or \";\" in line %d, put it in backticks if it is not a comment", sec.Name(), key.Name(), key.Line())
			}
		}
	}
}

// registerOption remembers which options Gitea knows, to report the unknown ones in app.ini
func (p *iniConfigProvider) registerOption(section, key, defaultVal string, hasDefault bool) {
	name := [2]string{section, key}
	if hasDefault {
		p.options.LoadOrStore(name, defaultVal)
		if old, _ := p.options.Load(name); old == nil {
			p.options.Store(name, defaultVal)
		}
		return
	}
	p.options.LoadOrStore(name, nil)
}

// declareOptions is for options which are only read under some condition, otherwise they would be reported as unknown
func declareOptions(rootCfg ConfigProvider, section string, keys ...string) {
	for _, key := range keys {
		rootCfg.Section(section).HasKey(key)
	}
}

// declareOptionsOf declares the options of a struct which could be passed to mustMapSetting
func declareOptionsOf(rootCfg ConfigProvider, section string, setting any) {
	if sec, ok := rootCfg.Section(section).(*iniConfigSection); ok {
		if err := sec.mapToStruct(reflect.ValueOf(setting).Elem(), false); err != nil {
			log.Fatal("Failed to declare %s settings: %v", section, err)
		}
	}
}

func mustMapSetting(rootCfg ConfigProvider, sectionName string, setting any) {
	if err := rootCfg.Section(sectionName).MapTo(setting); err != nil {
		log.Fatal("Failed to map %s settings: %v", sectionName, err)
	}
}

type StartupProblem struct {
	Level   log.Level
	Message string
}

// StartupProblems contains various startup problems, including: setting option, file/folder, etc
var StartupProblems []StartupProblem

func LogStartupProblem(skip int, level log.Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Log(skip+1, level, "%s", msg)
	StartupProblems = append(StartupProblems, StartupProblem{level, msg})
}

func deprecatedSetting(rootCfg ConfigProvider, oldSection, oldKey, newSection, newKey string) {
	if rootCfg.Section(oldSection).HasKey(oldKey) {
		LogStartupProblem(1, log.WARN, "Deprecation: config option `[%s].%s` present, please use `[%s].%s` instead", oldSection, oldKey, newSection, newKey)
	}
}

// deprecatedSettingDB adds a hint that the option has been moved to the database, app.ini is only its fallback
func deprecatedSettingDB(rootCfg ConfigProvider, oldSection, oldKey string) {
	if rootCfg.Section(oldSection).HasKey(oldKey) {
		LogStartupProblem(1, log.WARN, "Deprecation: config option `[%s].%s` present but it only takes effect until the option is saved in admin panel -> config setting", oldSection, oldKey)
	}
}

// removedSection warns that a whole config section no longer has any effect
func removedSection(rootCfg ConfigProvider, section, reason string) {
	if _, err := rootCfg.GetSection(section); err == nil { // also catches a section whose keys are all commented out
		LogStartupProblem(1, log.ERROR, "Removed: config section `[%s]` present but it won't take effect because %s, please remove it from app.ini", section, reason)
	}
}
