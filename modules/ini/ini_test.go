// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ini

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	f, err := Parse("\ufeff" + `
APP_NAME = Gitea: Git # comment
PASSWD = ab#cd;ef
quoted = "ab#cd;ef"
backtick = ` + "`a # b`" + `
multi = """line 1
 line 2"""
path = E:\
colon : value
- = first
- = second
%name = x
dup = 1
dup = 2
empty =

[sec] ; the brackets of ] this comment are part of the name
[a]
key = parent
ref = %(APP_NAME)s and %(key)s and %(missing)s
[a.b.c]
other = %(key)s
[inner]
empty =
APP_NAME =
ref = a%(empty)s%(APP_NAME)s
[A]
list = x, y\, z,, \n ,
`)
	require.NoError(t, err)
	for name, want := range map[string]string{
		"APP_NAME": "Gitea: Git",
		"PASSWD":   "ab",
		"quoted":   "ab#cd;ef",
		"backtick": "a # b",
		"multi":    "line 1\n line 2",
		"path":     `E:\`,
		"colon":    "value",
		"#1":       "first",
		"#2":       "second",
		"%name":    "x",
		"dup":      "2",
		"empty":    "",
	} {
		assert.Equal(t, want, f.Section("").Key(name).String(), name)
	}
	assert.Equal(t, 5, f.Section("").Key("backtick").Line())
	assert.True(t, f.Section("").Key("PASSWD").IsCutOff())
	assert.False(t, f.Section("").Key("APP_NAME").IsCutOff())
	assert.False(t, f.Section("").Key("quoted").IsCutOff())

	assert.NotNil(t, f.Section("sec] ; the brackets of "))
	f.SetReferenceDefault("a", "APP_NAME", "")
	assert.Equal(t, "Gitea: Git and parent and %(missing)s", f.Lookup("a", "ref").String())
	assert.Equal(t, "parent", f.Lookup("a.b.c", "other").String())
	f.SetReferenceDefault("inner", "APP_NAME", "")
	assert.Equal(t, "a", f.Lookup("inner", "ref").String())
	assert.Equal(t, "parent", f.Lookup("a.not.existing", "key").String())
	assert.Nil(t, f.Lookup("A", "key"))
	assert.Nil(t, f.Lookup("a", "APP_NAME"))
	assert.Equal(t, []string{"x", "y, z", "", `\n`}, f.Lookup("A", "list").Strings(","))

	for content, want := range map[string]string{
		"a = 1\n[sec\n":    `line 2: invalid section header "[sec"`,
		"a = 1\n\nabc\n":   `line 3: "abc" has no "="`,
		"= 1":              "line 1: empty key name",
		"a = 1\nb = `c\nd": "line 2: missing closing quote of the value",
	} {
		_, err := Parse(content)
		assert.EqualError(t, err, want)
	}
}

func TestExpandEndless(t *testing.T) {
	f, err := Parse("A = %(B)s\nB = %(A)s")
	require.NoError(t, err)
	assert.Equal(t, "%(B)s", f.Section("").Key("A").String())

	var sb strings.Builder
	for i := range 30 {
		_, _ = fmt.Fprintf(&sb, "K%d = %%(K%d)s%%(K%d)s\n", i, i+1, i+1)
	}
	f, err = Parse(sb.String() + "K30 = x\n")
	require.NoError(t, err)
	_, err = f.Section("").Key("K0").Expand()
	assert.ErrorContains(t, err, "expand to more than 65536 bytes")
}

func TestEdit(t *testing.T) {
	f, err := Parse(`# top

APP_NAME = x


[server]
# about the port
HTTP_PORT=3000 ; inline
dup = 1
dup = 2

;SSH_PORT = 22

# about the database
[database]
PASSWD = '"q"'
REMOVED = 1
[old]
k = 1`)
	require.NoError(t, err)
	set := func(section, key, value string) {
		sec, err := f.AddSection(section)
		require.NoError(t, err)
		require.NoError(t, sec.SetKey(key, value))
	}
	set("", "WORK_PATH", "/data")
	set("server", "HTTP_PORT", "a;b")
	set("server", "dup", "3")
	set("server", "ROOT_URL", "http://localhost/")
	set("database", "PASSWD", `"q"`)
	f.Section("database").DeleteKey("REMOVED")
	f.DeleteSection("old")
	set("new.sec", "multi", "a\n`b`")
	set("new.sec", "a=b", "c")
	_, err = f.AddSection("unused")
	require.NoError(t, err)
	content, err := f.Encode()
	require.NoError(t, err)
	assert.Equal(t, `# top

APP_NAME = x
WORK_PATH = /data


[server]
# about the port
HTTP_PORT=`+"`a;b`"+` ; inline
dup = 3
ROOT_URL = http://localhost/

;SSH_PORT = 22

# about the database
[database]
PASSWD = '"q"'

[new.sec]
multi = `+"`a\n`b``"+`
`+"`a=b`"+` = c
`, content)

	f, err = Parse(content)
	require.NoError(t, err)
	assert.Equal(t, "a;b", f.Section("server").Key("HTTP_PORT").Value())
	assert.Equal(t, "a\n`b`", f.Section("new.sec").Key("multi").Value())

	set("server", "HTTP_PORT", "`\"\"\"\n")
	_, err = f.Encode()
	assert.EqualError(t, err, "the value of [server] HTTP_PORT can't be written to an INI file")
	_, err = f.AddSection("a\nb")
	assert.EqualError(t, err, `invalid section name "a\nb"`)
	assert.EqualError(t, f.Section("").SetKey("", "x"), `invalid key name ""`)

	f, err = Parse("\ufeff[a]\r\nk = 1")
	require.NoError(t, err)
	set("", "root", "1")
	set("a", "l", "2")
	content, err = f.Encode()
	require.NoError(t, err)
	assert.Equal(t, "root = 1\r\n\r\n[a]\r\nk = 1\r\nl = 2\r\n", content)
}

func TestEncodeUnchanged(t *testing.T) {
	content, err := os.ReadFile("../../custom/conf/app.example.ini")
	require.NoError(t, err)
	f, err := Parse(string(content))
	require.NoError(t, err)
	encoded, err := f.Encode()
	require.NoError(t, err)
	assert.Equal(t, string(content), encoded)
}
