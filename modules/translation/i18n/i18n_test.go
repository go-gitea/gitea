// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package i18n

import (
	"fmt"
	"html/template"
	"strings"
	"testing"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/json"

	"github.com/stretchr/testify/assert"
)

func TestLocaleStore(t *testing.T) {
	testData1 := []byte(`
{
".dot.name": "Dot Name",
"fmt": "%[1]s %[2]s",
"only_in_default": "",

"section.sub": "Sub String",
"section.mixed": "test value; <span style=\"color: red; background: none;\">%s</span>"
}`)

	testData2 := []byte(`
{
	"fmt": "%[2]s %[1]s",
	"section.sub": "Changed Sub String"
}`)

	ls := NewLocaleStore()
	assert.NoError(t, ls.AddLocaleByJSON("lang1", "Lang1", testData1))
	assert.NoError(t, ls.AddLocaleByJSON("lang2", "Lang2", testData2))
	ls.SetDefaultLang("lang1")

	lang1, _ := ls.Locale("lang1")
	lang2, _ := ls.Locale("lang2")

	result := lang1.TrString("fmt", "a", "b")
	assert.Equal(t, "a b", result)

	result = lang2.TrString("fmt", "a", "b")
	assert.Equal(t, "b a", result)

	result = lang1.TrString("section.sub")
	assert.Equal(t, "Sub String", result)

	result = lang2.TrString("section.sub")
	assert.Equal(t, "Changed Sub String", result)

	langNone, _ := ls.Locale("none")
	result = langNone.TrString(".dot.name")
	assert.Equal(t, "Dot Name", result)

	result2 := lang2.TrHTML("section.mixed", "a&b")
	assert.EqualValues(t, `test value; <span style="color: red; background: none;">a&amp;b</span>`, result2)

	langs, descs := ls.ListLangNameDesc()
	assert.ElementsMatch(t, []string{"lang1", "lang2"}, langs)
	assert.ElementsMatch(t, []string{"Lang1", "Lang2"}, descs)

	found := lang1.HasKey("no-such")
	assert.False(t, found)
	found = lang2.HasKey("only_in_default")
	assert.True(t, found)

	assert.NoError(t, ls.Close())

	res := lang1.TrHTML("<no-such>")
	assert.Equal(t, "&lt;no-such&gt;", string(res))
}

func TestLocaleStoreBaseMessages(t *testing.T) {
	ls := NewLocaleStore()
	assert.NoError(t, ls.SetBaseMessages([]byte(`{"a":"base a","b":"base b","named":"from {source}"}`)))
	assert.NoError(t, ls.AddLocaleByJSON("lang1", "Lang1", []byte(`{"b":"lang1 b","named":"von %s"}`)))
	assert.NoError(t, ls.AddLocaleByJSON("lang2", "Lang2", nil))
	ls.SetDefaultLang("lang1")
	for _, lang := range []string{"lang1", "lang2"} {
		l, _ := ls.Locale(lang)
		assert.Equal(t, "base a", l.TrString("a"))
		assert.Equal(t, "lang1 b", l.TrString("b"))
		assert.Equal(t, "from x", l.TrString("named", map[string]any{"source": "x"}))
	}
}

func TestNamedPlaceholders(t *testing.T) {
	ls := NewLocaleStore()
	assert.NoError(t, ls.AddLocaleByJSON("lang1", "Lang1", []byte(`{"value":"From {source} & {literal}","link":"{linkStart}Sign in{linkEnd} to {repo}"}`)))
	ls.SetDefaultLang("lang1")
	lang1, _ := ls.Locale("lang1")
	value := map[string]any{"source": "<a>"}
	assert.EqualValues(t, "From &lt;a&gt; &amp; {literal}", lang1.TrHTML("value", value))
	assert.Equal(t, "From <a> & {literal}", lang1.TrString("value", value))
	assert.EqualValues(t, "&lt;no-such&gt;", lang1.TrHTML("<no-such>", value))

	link := map[string]any{"link": htmlutil.LinkTo("/?a&b"), "repo": template.HTML("<b>r</b>")}
	english := `<a href="/?a&amp;b">Sign in</a> to <b>r</b>`
	for i, c := range []struct{ message, want string }{
		{"{linkStart}Sign in{linkEnd} to {repo}", english},
		{"{linkStart}<i>{repo}{linkEnd}", `<a href="/?a&amp;b">&lt;i&gt;<b>r</b></a>`},
		{"{linkEnd}x{linkStart} {repo}", english},
		{"{linkStart}x {repo}", english},
		{"{linkStart}x{linkEnd} {renamed}", english},
		{"{linkStart}x{linkStart}y{linkEnd} {repo}", english},
		{"{link} {repo}", english},
		{"%s %s", english},
	} {
		lang := fmt.Sprintf("other%d", i)
		message, err := json.Marshal(map[string]string{"link": c.message})
		assert.NoError(t, err)
		assert.NoError(t, ls.AddLocaleByJSON(lang, lang, message))
		other, _ := ls.Locale(lang)
		assert.EqualValues(t, c.want, other.TrHTML("link", link), c.message)
	}
}

type stringerPointerReceiver struct {
	s string
}

func (s *stringerPointerReceiver) String() string {
	return s.s
}

type stringerStructReceiver struct {
	s string
}

func (s stringerStructReceiver) String() string {
	return s.s
}

type errorStructReceiver struct {
	s string
}

func (e errorStructReceiver) Error() string {
	return e.s
}

type errorPointerReceiver struct {
	s string
}

func (e *errorPointerReceiver) Error() string {
	return e.s
}

func TestLocaleWithTemplate(t *testing.T) {
	ls := NewLocaleStore()
	assert.NoError(t, ls.AddLocaleByJSON("lang1", "Lang1", []byte(`{"key":"<a>%s</a>"}`)))
	lang1, _ := ls.Locale("lang1")

	tmpl := template.New("test").Funcs(template.FuncMap{"tr": lang1.TrHTML})
	tmpl = template.Must(tmpl.Parse(`{{tr "key" .var}}`))

	cases := []struct {
		in   any
		want string
	}{
		{"<str>", "<a>&lt;str&gt;</a>"},
		{[]byte("<bytes>"), "<a>[60 98 121 116 101 115 62]</a>"},
		{template.HTML("<html>"), "<a><html></a>"},
		{stringerPointerReceiver{"<stringerPointerReceiver>"}, "<a>{&lt;stringerPointerReceiver&gt;}</a>"},
		{&stringerPointerReceiver{"<stringerPointerReceiver ptr>"}, "<a>&lt;stringerPointerReceiver ptr&gt;</a>"},
		{stringerStructReceiver{"<stringerStructReceiver>"}, "<a>&lt;stringerStructReceiver&gt;</a>"},
		{&stringerStructReceiver{"<stringerStructReceiver ptr>"}, "<a>&lt;stringerStructReceiver ptr&gt;</a>"},
		{errorStructReceiver{"<errorStructReceiver>"}, "<a>&lt;errorStructReceiver&gt;</a>"},
		{&errorStructReceiver{"<errorStructReceiver ptr>"}, "<a>&lt;errorStructReceiver ptr&gt;</a>"},
		{errorPointerReceiver{"<errorPointerReceiver>"}, "<a>{&lt;errorPointerReceiver&gt;}</a>"},
		{&errorPointerReceiver{"<errorPointerReceiver ptr>"}, "<a>&lt;errorPointerReceiver ptr&gt;</a>"},
	}

	buf := &strings.Builder{}
	for _, c := range cases {
		buf.Reset()
		assert.NoError(t, tmpl.Execute(buf, map[string]any{"var": c.in}))
		assert.Equal(t, c.want, buf.String())
	}
}
