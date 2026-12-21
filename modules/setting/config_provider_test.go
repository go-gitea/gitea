// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"testing"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestConfigProviderBehaviors(t *testing.T) {
	t.Run("ReadHasNoSideEffect", func(t *testing.T) {
		cfg, _ := NewConfigProviderFromData(`
[foo]
key =
`)
		sec := cfg.Section("foo")
		secSub := cfg.Section("foo.bar")
		assert.Equal(t, "1", secSub.Key("key").MustString("1"))
		assert.Empty(t, sec.Key("key").String())
		assert.False(t, sec.HasKey("other"))
		assert.Equal(t, 2, sec.Key("other").MustInt(2))
		assert.False(t, sec.HasKey("other"))

		secSub.Key("key").SetValue("sub")
		assert.Equal(t, "sub", secSub.Key("key").String())
		assert.Empty(t, sec.Key("key").String())
	})

	t.Run("SubsectionSeeParentKeys", func(t *testing.T) {
		cfg, _ := NewConfigProviderFromData(`
[foo]
key = 123
`)
		secSub := cfg.Section("foo.bar.xxx")
		assert.Equal(t, "123", secSub.Key("key").String())
	})
	t.Run("TrailingSlash", func(t *testing.T) {
		cfg, _ := NewConfigProviderFromData(`
[foo]
key = E:\
xxx = yyy
`)
		sec := cfg.Section("foo")
		assert.Equal(t, "E:\\", sec.Key("key").String())
		assert.Equal(t, "yyy", sec.Key("xxx").String())
	})
}

func TestConfigProviderHelper(t *testing.T) {
	cfg, _ := NewConfigProviderFromData(`
[foo]
empty =
key = 123
`)

	sec := cfg.Section("foo")
	secSub := cfg.Section("foo.bar")

	// test empty key
	assert.Equal(t, "def", ConfigSectionKeyString(sec, "empty", "def"))
	assert.Equal(t, "xyz", ConfigSectionKeyString(secSub, "empty", "xyz"))

	// test non-inherited key, only see the keys in current section
	assert.NotNil(t, ConfigSectionKey(sec, "key"))
	assert.Nil(t, ConfigSectionKey(secSub, "key"))

	// test default behavior
	assert.Equal(t, "123", ConfigSectionKeyString(sec, "key"))
	assert.Empty(t, ConfigSectionKeyString(secSub, "key"))
	assert.Equal(t, "def", ConfigSectionKeyString(secSub, "key", "def"))

	assert.Equal(t, "123", ConfigInheritedKeyString(secSub, "key"))
}

func TestNewConfigProviderFromFile(t *testing.T) {
	cfg, err := NewConfigProviderFromFile("no-such.ini")
	assert.NoError(t, err)
	assert.True(t, cfg.IsLoadedFromEmpty())

	// load non-existing file and save
	testFile := t.TempDir() + "/test.ini"
	testFile1 := t.TempDir() + "/test1.ini"
	cfg, err = NewConfigProviderFromFile(testFile)
	assert.NoError(t, err)

	sec, _ := cfg.NewSection("foo")
	_, _ = sec.NewKey("k1", "a")
	assert.NoError(t, cfg.Save())
	_, _ = sec.NewKey("k2", "b")
	assert.NoError(t, cfg.SaveTo(testFile1))

	bs, err := os.ReadFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "[foo]\nk1 = a\n", string(bs))

	bs, err = os.ReadFile(testFile1)
	assert.NoError(t, err)
	assert.Equal(t, "[foo]\nk1 = a\nk2 = b\n", string(bs))

	// load existing file and save
	cfg, err = NewConfigProviderFromFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "a", cfg.Section("foo").Key("k1").String())
	sec, _ = cfg.NewSection("bar")
	_, _ = sec.NewKey("k1", "b")
	assert.NoError(t, cfg.Save())
	bs, err = os.ReadFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "[foo]\nk1 = a\n\n[bar]\nk1 = b\n", string(bs))
}

func TestDisableSaving(t *testing.T) {
	testFile := t.TempDir() + "/test.ini"
	_ = os.WriteFile(testFile, []byte("k1=a\nk2=b"), 0o644)
	cfg, err := NewConfigProviderFromFile(testFile)
	assert.NoError(t, err)

	cfg.DisableSaving()
	err = cfg.Save()
	assert.ErrorIs(t, err, errDisableSaving)

	saveCfg, err := cfg.PrepareSaving()
	assert.NoError(t, err)

	saveCfg.Section("").Key("k1").MustString("x")
	saveCfg.Section("").Key("k2").SetValue("y")
	saveCfg.Section("").Key("k3").SetValue("z")
	err = saveCfg.Save()
	assert.NoError(t, err)

	bs, err := os.ReadFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "k1=a\nk2=y\nk3 = z\n", string(bs))
}

func TestConfigValueRead(t *testing.T) {
	cfg, _ := NewConfigProviderFromData(`
neg = -1
zero = 0
hour = 1h
`)
	assert.Equal(t, -1*time.Second, cfg.Section("").Key("neg").MustDuration(9999))
	assert.EqualValues(t, 0, cfg.Section("").Key("zero").MustDuration(9999))
	assert.Equal(t, time.Hour, cfg.Section("").Key("hour").MustDuration(9999))
	assert.Equal(t, time.Duration(9999), cfg.Section("").Key("def").MustDuration(9999))
}

func TestConfigReferenceToDefault(t *testing.T) {
	cfg, err := NewConfigProviderFromData("[server]\nROOT_URL = http://%(DOMAIN)s:%(HTTP_PORT)s/\nDOMAIN = localhost\n[server.sub]\nURL = %(HTTP_PORT)s")
	assert.NoError(t, err)
	sec := cfg.Section("server")
	assert.Equal(t, "http://localhost:%(HTTP_PORT)s/", sec.Key("ROOT_URL").String())
	assert.Equal(t, "3000", sec.Key("HTTP_PORT").MustString("3000"))
	assert.Equal(t, "http://localhost:3000/", sec.Key("ROOT_URL").String())
	assert.Equal(t, "3000", cfg.Section("server.sub").Key("URL").String())
	assert.False(t, sec.HasKey("HTTP_PORT"))
	sec.Key("HTTP_PORT").SetValue("3001")
	assert.Equal(t, "http://localhost:3001/", sec.Key("ROOT_URL").String())
}

func TestInvalidValues(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()

	cfg, err := NewConfigProviderFromData("[a]\nBOOL = ture\nINT = 1x\nEMPTY =\nIN = x\nDUR = 0\nFLOAT = 1.5\n[a.b]\n")
	assert.NoError(t, err)
	for _, name := range []string{"a", "a.b"} { // each option is reported once
		sec := cfg.Section(name)
		assert.True(t, sec.Key("BOOL").MustBool(true))
		assert.Equal(t, 3, sec.Key("INT").MustInt(3))
		assert.Equal(t, 4, sec.Key("EMPTY").MustInt(4))
		assert.Equal(t, 5, sec.Key("MISSING").MustInt(5))
		assert.Equal(t, "y", sec.Key("IN").In("y", []string{"y", "z"}))
		mapped := struct {
			Dur   time.Duration
			Float float64
		}{Dur: time.Minute}
		assert.NoError(t, sec.MapTo(&mapped))
		assert.Equal(t, time.Minute, mapped.Dur)
	}
	assert.Equal(t, []StartupProblem{
		{log.ERROR, "Invalid config option `[a].BOOL`: \"ture\" can't be used as bool, using \"true\" instead"},
		{log.ERROR, "Invalid config option `[a].INT`: \"1x\" can't be used as int, using \"3\" instead"},
		{log.ERROR, "Invalid config option `[a].IN`: \"x\" is not one of [\"y\" \"z\"], using \"y\" instead"},
		{log.ERROR, "Invalid config option `[a].DUR`: \"0\" can't be used as time.Duration, using \"1m0s\" instead"},
	}, StartupProblems)
}

func TestRemovedSection(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()

	cfg, err := NewConfigProviderFromData("[federation]\nENABLED = true\n[empty]\n;KEY = 1\n")
	assert.NoError(t, err)
	removedSection(cfg, "other", "x")
	assert.Empty(t, StartupProblems)
	removedSection(cfg, "federation", "x")
	removedSection(cfg, "empty", "x")
	assert.Len(t, StartupProblems, 2)
}
