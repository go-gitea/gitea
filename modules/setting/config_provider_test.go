// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"os"
	"testing"
	"time"

	"gitea.dev/modules/consts"
	"gitea.dev/modules/log"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestConfigReadHasNoSideEffect(t *testing.T) {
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
	assert.NoError(t, os.Chmod(testFile, 0o644))
	cfg, err = NewConfigProviderFromFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "a", cfg.Section("foo").Key("k1").String())
	sec, _ = cfg.NewSection("bar")
	_, _ = sec.NewKey("k1", "b")
	assert.NoError(t, cfg.Save())
	bs, err = os.ReadFile(testFile)
	assert.NoError(t, err)
	assert.Equal(t, "[foo]\nk1 = a\n\n[bar]\nk1 = b\n", string(bs))
	if !consts.IsWindows {
		fi, err := os.Stat(testFile)
		assert.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}
}

func TestMapToDuration(t *testing.T) {
	cfg, err := NewConfigProviderFromData("[actions]\nZOMBIE_TASK_TIMEOUT = -1\nENDLESS_TASK_TIMEOUT = 0\n")
	assert.NoError(t, err)
	opts := struct {
		ZombieTaskTimeout, EndlessTaskTimeout, AbandonedJobTimeout time.Duration
	}{1, 2, 3}
	cfg.Section("actions").MapTo(&opts)
	assert.Equal(t, []time.Duration{-time.Second, 0, 3}, []time.Duration{opts.ZombieTaskTimeout, opts.EndlessTaskTimeout, opts.AbandonedJobTimeout})
}

func TestMapToBytes(t *testing.T) {
	test := func(value string) int64 {
		cfg, err := NewConfigProviderFromData("[packages]")
		assert.NoError(t, err)
		sec := cfg.Section("packages")
		sec.NewKey("LIMIT_SIZE_GO", value)

		opts := struct {
			LimitSizeGo int64
		}{-1}
		sec.MapTo(&opts)
		return opts.LimitSizeGo
	}

	assert.EqualValues(t, -1, test(""))
	assert.EqualValues(t, -1, test("-1"))
	assert.EqualValues(t, 0, test("0"))
	assert.EqualValues(t, 1, test("1"))
	assert.EqualValues(t, 10000, test("10000"))
	assert.EqualValues(t, 1000000, test("1 mb"))
	assert.EqualValues(t, 1048576, test("1mib"))
	assert.EqualValues(t, 1782579, test("1.7mib"))
	assert.EqualValues(t, -1, test("1 yib"))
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

	cfg, err := NewConfigProviderFromData("[a]\nBOOL = ture\nINT = 1x\nEMPTY =\nDUR = 0\nLONG = 86400000000000\nYES = yes\n[a.b]\n")
	assert.NoError(t, err)
	for _, name := range []string{"a", "a.b"} {
		sec := cfg.Section(name)
		assert.True(t, sec.Key("BOOL").MustBool(true))
		assert.Equal(t, 3, sec.Key("INT").MustInt(3))
		assert.Equal(t, 4, sec.Key("EMPTY").MustInt(4))
		assert.Equal(t, 5, sec.Key("MISSING").MustInt(5))
		mapped := struct{ Dur, Long time.Duration }{time.Minute, time.Hour}
		sec.MapTo(&mapped)
		assert.Equal(t, time.Minute, mapped.Dur)
		assert.Equal(t, time.Hour, mapped.Long)
	}
	assert.False(t, ConfigSectionKeyBool(cfg.Section("a"), "YES"))
	assert.Equal(t, []StartupProblem{
		{log.ERROR, "Invalid config option `[a].BOOL`: \"ture\" is not a valid bool, using \"true\" instead"},
		{log.ERROR, "Invalid config option `[a].INT`: \"1x\" is not a valid number, using \"3\" instead"},
		{log.ERROR, "Invalid config option `[a].DUR`: \"0\" is not a positive duration, using \"1m\" instead"},
		{log.ERROR, "Invalid config option `[a].LONG`: \"86400000000000\" is not a valid duration, using \"1h\" instead"},
		{log.ERROR, "Invalid config option `[a].YES`: \"yes\" must be \"true\" or \"false\", using \"false\" instead"},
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
