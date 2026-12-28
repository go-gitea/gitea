// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"
	"gitea.dev/services/gitdiff"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToChangedFile(t *testing.T) {
	// the output of "git diff --src-prefix=\a/ --dst-prefix=\b/" which is used to get the changed files of a pull request
	const patch = `diff --git "\\a/image.png" "\\b/image.png"
index 6772730..4e0e1df 100644
Binary files "\\a/image.png" and "\\b/image.png" differ
diff --git "\\a/run.sh" "\\b/run.sh"
old mode 100644
new mode 100755
diff --git "\\a/text.txt" "\\b/text.txt"
index de98044..7be73ce 100644
--- "\\a/text.txt"
+++ "\\b/text.txt"
@@ -1,3 +1,3 @@
 a
-b
+B
 c
`
	diff, err := gitdiff.ParsePatch(t.Context(), setting.Git.MaxGitDiffLines, setting.Git.MaxGitDiffLineCharacters, setting.Git.MaxGitDiffFiles, strings.NewReader(patch))
	require.NoError(t, err)
	require.Len(t, diff.Files, 3)

	repo := &repo_model.Repository{OwnerName: "user2", Name: "repo1"}
	statuses := map[string]string{}
	for _, file := range diff.Files {
		changedFile := ToChangedFile(file, repo, "4e0e1df")
		statuses[changedFile.Filename] = changedFile.Status
	}
	assert.Equal(t, map[string]string{
		"image.png": "changed", // the content of a binary file is changed, although there is no line stat
		"run.sh":    "unchanged",
		"text.txt":  "changed",
	}, statuses)
}
