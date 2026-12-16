// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"strings"
	"testing"

	"gitea.dev/modules/setting"
	testModule "gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestCamoHandleLink(t *testing.T) {
	defer testModule.MockVariableValue(&setting.AppURL, "https://gitea.com")()
	defer testModule.MockVariableValue(&setting.Camo)()
	// Test media proxy
	setting.Camo.Enabled = true
	setting.Camo.Always = false
	setting.Camo.ServerURL = "https://image.proxy"
	setting.Camo.HMACKey = "geheim"
	dataURL := "data:image/png;base64,i//V"
	test := func(expectedHTTPS string) {
		assert.Equal(t, dataURL, camoHandleLink(dataURL))
		assert.Equal(t,
			"https://gitea.com/img.jpg",
			camoHandleLink("https://gitea.com/img.jpg"))
		assert.Equal(t, expectedHTTPS, camoHandleLink("https://testimages.org/img.jpg"))
		assert.Equal(t,
			"https://image.proxy/eivin43gJwGVIjR9MiYYtFIk0mw/aHR0cDovL3Rlc3RpbWFnZXMub3JnL2ltZy5qcGc",
			camoHandleLink("http://testimages.org/img.jpg"))
	}

	test("https://testimages.org/img.jpg")
	setting.Camo.Always = true
	test("https://image.proxy/tkdlvmqpbIr7SjONfHNgEU622y0/aHR0cHM6Ly90ZXN0aW1hZ2VzLm9yZy9pbWcuanBn")
	for _, schemeRelative := range []string{"//", `\\`, `/\`, `\/`} {
		assert.Equal(t, CamoEncode("https://testimages.org/img.jpg"), camoHandleLink(schemeRelative+"testimages.org/img.jpg"))
	}
	assert.Equal(t, CamoEncode("https://testimages.org/img.jpg"), camoHandleLink(" https://testimages.org/img.jpg\n"))
	assert.Equal(t, CamoEncode("https://testimages.org/img%zz.jpg"), camoHandleLink("https://testimages.org/img%zz.jpg"))
	// a host that only starts with the proxy's host is not the proxy
	assert.Equal(t,
		"https://image.proxy/-TSgC1PuTYIopvAzbPsd36D74jE/aHR0cHM6Ly9pbWFnZS5wcm94eS50ZXN0aW1hZ2VzLm9yZy9pbWcuanBn",
		camoHandleLink("https://image.proxy.testimages.org/img.jpg"))
}

func TestCamoPostProcess(t *testing.T) {
	defer testModule.MockVariableValue(&setting.Camo)()
	setting.Camo.Enabled = true
	setting.Camo.ServerURL = "https://image.proxy"
	for _, input := range []string{
		`<pre><img src="http://testimages.org/img.jpg"></pre>`,
		`<code><img src="http://testimages.org/img.jpg"></code>`,
		`<math><mtext><img src="http://testimages.org/img.jpg"></mtext></math>`,
		`<video><img src="http://testimages.org/img.jpg"></video>`,
		`<span data-attr-class="emoji"><img src="http://testimages.org/img.jpg"></span>`, // not an emoji made by the post-processor
	} {
		var res strings.Builder
		assert.NoError(t, PostProcessDefault(NewTestRenderContext(), strings.NewReader(input), &res))
		assert.Contains(t, res.String(), `<img src="https://image.proxy/`, input)
	}
}
