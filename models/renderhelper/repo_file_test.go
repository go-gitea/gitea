// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"path"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	_ "gitea.dev/modules/markup/csv"
	_ "gitea.dev/modules/markup/orgmode"

	"github.com/stretchr/testify/assert"
)

func TestRepoFile(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	t.Run("AutoLink", func(t *testing.T) {
		rctx := NewRenderContextRepoFile(t.Context(), repo1).WithMarkupType(markdown.MarkupName)
		rendered, err := testRenderString(rctx, `
65f1bf27bc3bf70f64657658635e66094edbcb4d
#1
@user2
`)
		assert.NoError(t, err)
		assert.Equal(t,
			`<p><a href="/user2/repo1/commit/65f1bf27bc3bf70f64657658635e66094edbcb4d" rel="nofollow"><code>65f1bf27bc</code></a>
#1
<a href="/user2" class="user-mention" rel="nofollow">@user2</a></p>
`, rendered)
	})

	t.Run("AbsoluteAndRelative", func(t *testing.T) {
		rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{CurrentRefSubURL: "branch/main"}).
			WithMarkupType(markdown.MarkupName)
		rendered, err := testRenderString(rctx, `
[/test](/test)
[./test](./test)
![/image](/image)
![./image](./image)
`)
		assert.NoError(t, err)
		assert.Equal(t,
			`<p><a href="/user2/repo1/src/branch/main/test" rel="nofollow">/test</a>
<a href="/user2/repo1/src/branch/main/test" rel="nofollow">./test</a>
<a href="/user2/repo1/src/branch/main/image" target="_blank" rel="nofollow noopener"><img src="/user2/repo1/media/branch/main/image" alt="/image"/></a>
<a href="/user2/repo1/src/branch/main/image" target="_blank" rel="nofollow noopener"><img src="/user2/repo1/media/branch/main/image" alt="./image"/></a></p>
`, rendered)
	})

	t.Run("WithCurrentRefSubURL", func(t *testing.T) {
		rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{CurrentRefSubURL: "/commit/1234"}).
			WithMarkupType(markdown.MarkupName)
		rendered, err := testRenderString(rctx, `
[/test](/test)
![/image](/image)
`)
		assert.NoError(t, err)
		assert.Equal(t, `<p><a href="/user2/repo1/src/commit/1234/test" rel="nofollow">/test</a>
<a href="/user2/repo1/src/commit/1234/image" target="_blank" rel="nofollow noopener"><img src="/user2/repo1/media/commit/1234/image" alt="/image"/></a></p>
`, rendered)
	})

	t.Run("WithCurrentRefSubURLByTag", func(t *testing.T) {
		rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{
			CurrentRefSubURL: "/commit/1234",
			CurrentTreePath:  "my dir",
		}).
			WithMarkupType(markdown.MarkupName)
		rendered, err := testRenderString(rctx, `
<img src="LINK">
<video src="LINK">
`)
		assert.NoError(t, err)
		assert.Equal(t, `<a href="/user2/repo1/src/commit/1234/my%20dir/LINK" target="_blank" rel="nofollow noopener"><img src="/user2/repo1/media/commit/1234/my%20dir/LINK"/></a>
<video src="/user2/repo1/media/commit/1234/my%20dir/LINK">
</video>`, rendered)
	})

	t.Run("PictureSource", func(t *testing.T) {
		rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{CurrentRefSubURL: "branch/main"}).
			WithMarkupType(markdown.MarkupName)
		rendered, err := testRenderString(rctx, `<picture><source media="(prefers-color-scheme: dark)" srcset="dark.svg"><img src="light.svg"></picture>`)
		assert.NoError(t, err)
		assert.Equal(t, test.NormalizeHTMLSpaces(`
<p>
	<a href="/user2/repo1/src/branch/main/light.svg" target="_blank" rel="nofollow noopener">
		<picture>
			<source media="(prefers-color-scheme: dark)" srcset="/user2/repo1/media/branch/main/dark.svg"/>
			<img src="/user2/repo1/media/branch/main/light.svg"/>
		</picture>
	</a>
</p>
`), test.NormalizeHTMLSpaces(rendered))
	})

	t.Run("OrgMode", func(t *testing.T) {
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		t.Run("Links", func(t *testing.T) {
			rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{
				CurrentRefSubURL: "/commit/1234",
				CurrentTreePath:  "my dir",
			}).WithRelativePath("my dir/a.org")

			rendered, err := testRenderString(rctx, `
[[https://google.com/]]
[[ImageLink.svg][The Image Desc]]
`)
			assert.NoError(t, err)
			assert.Equal(t, `<p>
<a href="https://google.com/" rel="nofollow">https://google.com/</a>
<a href="/user2/repo1/src/commit/1234/my%20dir/ImageLink.svg" rel="nofollow">The Image Desc</a></p>
`, rendered)
		})

		t.Run("CodeHighlight", func(t *testing.T) {
			rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{}).WithRelativePath("my-dir/a.org")

			rendered, err := testRenderString(rctx, `
#+begin_src c
int a = 1;
#+end_src
`)
			assert.NoError(t, err)
			assert.Equal(t, `<div>
<pre class="code-block"><code class="chroma language-c"><span class="kt">int</span> <span class="n">a</span> <span class="o">=</span> <span class="mi">1</span><span class="p">;</span></code></pre>
</div>
`, rendered)
		})
	})

	t.Run("CSVViewRaw", func(t *testing.T) {
		defer test.MockVariableValue(&setting.UI.CSV.MaxRows, 1)()
		for treePath, rawLink := range map[string]string{
			"a.csv":           "/user2/repo1/raw/branch/main/a.csv",
			"my dir/a #1.csv": "/user2/repo1/raw/branch/main/my%20dir/a%20%231.csv",
		} {
			rctx := NewRenderContextRepoFile(t.Context(), repo1, RepoFileOptions{
				CurrentRefSubURL: "branch/main",
				CurrentTreePath:  path.Dir(treePath),
			}).WithRelativePath(treePath)
			rendered, err := testRenderString(rctx, "1\n2\n")
			assert.NoError(t, err)
			assert.Contains(t, rendered, `<a href="`+rawLink+`" rel="nofollow">View Raw</a>`)
		}
	})
}
