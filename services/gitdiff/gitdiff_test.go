// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitdiff

import (
	"html/template"
	"strconv"
	"strings"
	"testing"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/translation"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetDiffSkipTo(t *testing.T) {
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{{Ref: "refs/heads/main", Files: []git.FastImportFile{
		{Path: "a.txt", Content: "a\n"}, {Path: "b.txt", Content: "b\n"}, {Path: "c.txt", Content: "c\n"},
	}}})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	opts := &DiffOptions{
		AfterCommitID:     "main",
		SkipTo:            "b.txt",
		MaxLines:          setting.Git.MaxGitDiffLines,
		MaxLineCharacters: setting.Git.MaxGitDiffLineCharacters,
		MaxFiles:          setting.Git.MaxGitDiffFiles,
	}
	diff, err := GetDiffForAPI(t.Context(), gitRepo, opts)
	require.NoError(t, err)
	require.Len(t, diff.Files, 2)
	assert.Equal(t, "b.txt", diff.Files[0].Name)

	opts.SkipTo = ""
	diff, err = GetDiffForAPI(t.Context(), gitRepo, opts, "*.txt")
	require.NoError(t, err)
	assert.Empty(t, diff.Files)
}

func TestParsePatch_singlefile(t *testing.T) {
	type testcase struct {
		name        string
		gitdiff     string
		wantErr     bool
		addition    int
		deletion    int
		oldFilename string
		filename    string
	}

	tests := []testcase{
		{
			name: "same name",
			gitdiff: `diff --git "\\a/README.md" "\\b/README.md"
--- "\\a/README.md"
+++ "\\b/README.md"
@@ -1,3 +1,6 @@
 # gitea-github-migrator
+
+ Build Status
- Latest Release
 Docker Pulls
+ cut off
+ cut off
`,
			addition:    4,
			deletion:    1,
			filename:    "README.md",
			oldFilename: "README.md",
		},
		{
			name: `A \ B`,
			gitdiff: `diff --git "a/A \\ B" "b/A \\ B"
--- "a/A \\ B"
+++ "b/A \\ B"
@@ -1,3 +1,6 @@
 # gitea-github-migrator
+
+ Build Status
- Latest Release
 Docker Pulls
+ cut off
+ cut off`,
			addition:    4,
			deletion:    1,
			filename:    `A \ B`,
			oldFilename: `A \ B`,
		},
		{
			name: "really weird filename",
			gitdiff: `diff --git "\\a/a b/file b/a a/file" "\\b/a b/file b/a a/file"
index d2186f1..f5c8ed2 100644
--- "\\a/a b/file b/a a/file"	` + `
+++ "\\b/a b/file b/a a/file"	` + `
@@ -1,3 +1,2 @@
 Create a weird file.
 ` + `
-and what does diff do here?
\ No newline at end of file`,
			addition:    0,
			deletion:    1,
			filename:    "a b/file b/a a/file",
			oldFilename: "a b/file b/a a/file",
		},
		{
			name: "delete file with blanks",
			gitdiff: `diff --git "\\a/file with blanks" "\\b/file with blanks"
deleted file mode 100644
index 898651a..0000000
--- "\\a/file with blanks" ` + `
+++ /dev/null
@@ -1,5 +0,0 @@
-a blank file
-
-has a couple o line
-
-the 5th line is the last
`,
			addition:    0,
			deletion:    5,
			filename:    "file with blanks",
			oldFilename: "file with blanks",
		},
		{
			name: "rename a—as",
			gitdiff: `diff --git "a/\360\243\220\265b\342\200\240vs" "b/a\342\200\224as"
similarity index 100%
rename from "\360\243\220\265b\342\200\240vs"
rename to "a\342\200\224as"
`,
			addition:    0,
			deletion:    0,
			oldFilename: "𣐵b†vs",
			filename:    "a—as",
		},
		{
			name: "rename with spaces",
			gitdiff: `diff --git "\\a/a b/file b/a a/file" "\\b/a b/a a/file b/b file"
similarity index 100%
rename from a b/file b/a a/file
rename to a b/a a/file b/b file
`,
			oldFilename: "a b/file b/a a/file",
			filename:    "a b/a a/file b/b file",
		},
		{
			name: "ambiguous deleted",
			gitdiff: `diff --git a/b b/b b/b b/b
deleted file mode 100644
index 92e798b..0000000
--- a/b b/b` + "\t" + `
+++ /dev/null
@@ -1 +0,0 @@
-b b/b
`,
			oldFilename: "b b/b",
			filename:    "b b/b",
			addition:    0,
			deletion:    1,
		},
		{
			name: "ambiguous addition",
			gitdiff: `diff --git a/b b/b b/b b/b
new file mode 100644
index 0000000..92e798b
--- /dev/null
+++ b/b b/b` + "\t" + `
@@ -0,0 +1 @@
+b b/b
`,
			oldFilename: "b b/b",
			filename:    "b b/b",
			addition:    1,
			deletion:    0,
		},
		{
			name: "ambiguous rename 1",
			gitdiff: `diff --git a/b b/b b/b b/b b/b b/b
similarity index 100%
rename from b b/b b/b b/b b/b
rename to b
`,
			oldFilename: "b b/b b/b b/b b/b",
			filename:    "b",
		},
		{
			name: "ambiguous rename 2",
			gitdiff: `diff --git a/b b/b b/b b/b b/b b/b
similarity index 100%
rename from b b/b b/b b/b
rename to b b/b
`,
			oldFilename: "b b/b b/b b/b",
			filename:    "b b/b",
		},
		{
			name: "minuses-and-pluses",
			gitdiff: `diff --git a/minuses-and-pluses b/minuses-and-pluses
index 6961180..9ba1a00 100644
--- a/minuses-and-pluses
+++ b/minuses-and-pluses
@@ -1,4 +1,4 @@
--- 1st line
-++ 2nd line
--- 3rd line
-++ 4th line
+++ 1st line
+-- 2nd line
+++ 3rd line
+-- 4th line
`,
			oldFilename: "minuses-and-pluses",
			filename:    "minuses-and-pluses",
			addition:    4,
			deletion:    4,
		},
	}

	for _, testcase := range tests {
		t.Run(testcase.name, func(t *testing.T) {
			got, err := ParsePatch(t.Context(), setting.Git.MaxGitDiffLines, setting.Git.MaxGitDiffLineCharacters, setting.Git.MaxGitDiffFiles, strings.NewReader(testcase.gitdiff))
			if (err != nil) != testcase.wantErr {
				t.Errorf("ParsePatch(%q) error = %v, wantErr %v", testcase.name, err, testcase.wantErr)
				return
			}

			gotMarshaled, _ := json.MarshalIndent(got, "", "  ")
			if len(got.Files) != 1 {
				t.Errorf("ParsePath(%q) did not receive 1 file:\n%s", testcase.name, string(gotMarshaled))
				return
			}
			file := got.Files[0]
			if file.Addition != testcase.addition {
				t.Errorf("ParsePath(%q) does not have correct file addition %d, wanted %d", testcase.name, file.Addition, testcase.addition)
			}
			if file.Deletion != testcase.deletion {
				t.Errorf("ParsePath(%q) did not have correct file deletion %d, wanted %d", testcase.name, file.Deletion, testcase.deletion)
			}
			if file.OldName != testcase.oldFilename {
				t.Errorf("ParsePath(%q) did not have correct OldName %q, wanted %q", testcase.name, file.OldName, testcase.oldFilename)
			}
			if file.Name != testcase.filename {
				t.Errorf("ParsePath(%q) did not have correct Name %q, wanted %q", testcase.name, file.Name, testcase.filename)
			}
		})
	}

	// Test max lines
	diffBuilder := &strings.Builder{}

	diff := `diff --git a/newfile2 b/newfile2
new file mode 100644
index 0000000..6bb8f39
--- /dev/null
+++ b/newfile2
@@ -0,0 +1,35 @@
`
	diffBuilder.WriteString(diff)

	for i := range 35 {
		diffBuilder.WriteString("+line" + strconv.Itoa(i) + "\n")
	}
	diff = diffBuilder.String()
	checkLimits := func(maxLines, maxCharacters int, incomplete bool) {
		result, err := ParsePatch(t.Context(), maxLines, maxCharacters, setting.Git.MaxGitDiffFiles, strings.NewReader(diff))
		if err != nil {
			t.Errorf("There should not be an error: %v", err)
		}
		if result.Files[0].IsIncomplete != incomplete {
			if incomplete {
				t.Errorf("Files should be incomplete! %v", result.Files[0])
			} else {
				t.Errorf("Files should not be incomplete! %v", result.Files[0])
			}
		}
	}
	checkLimits(20, setting.Git.MaxGitDiffLineCharacters, true)
	checkLimits(40, setting.Git.MaxGitDiffLineCharacters, false)
	checkLimits(40, 5, false)

	// Test max characters
	diff = `diff --git a/newfile2 b/newfile2
new file mode 100644
index 0000000..6bb8f39
--- /dev/null
+++ b/newfile2
@@ -0,0 +1,35 @@
`
	diffBuilder.Reset()
	diffBuilder.WriteString(diff)

	for i := range 33 {
		diffBuilder.WriteString("+line" + strconv.Itoa(i) + "\n")
	}
	diffBuilder.WriteString("+line33")
	for range 512 {
		diffBuilder.WriteString("0123456789ABCDEF")
	}
	diffBuilder.WriteByte('\n')
	diffBuilder.WriteString("+line" + strconv.Itoa(34) + "\n")
	diffBuilder.WriteString("+line" + strconv.Itoa(35) + "\n")
	diff = diffBuilder.String()

	checkLimits(20, 4096, true)
	checkLimits(40, 4096, false)

	for _, header := range []string{
		`diff --git "a/README.md" "b/README.md"
--- a/README.md
+++ b/README.md`,
		`diff --git "a/A \\ B" "b/A \\ B"
--- "a/A \\ B"
+++ "b/A \\ B"`,
		`diff --git "a/A \\ B" b/A/B
--- "a/A \\ B"
+++ b/A/B`,
		`diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md`,
	} {
		_, err := ParsePatch(t.Context(), setting.Git.MaxGitDiffLines, setting.Git.MaxGitDiffLineCharacters, setting.Git.MaxGitDiffFiles, strings.NewReader(header+`
@@ -1,3 +1,6 @@
 # gitea-github-migrator
+
+ Build Status
- Latest Release
 Docker Pulls
+ cut off
+ cut off`))
		if err != nil {
			t.Errorf("ParsePatch failed: %s", err)
		}
	}
}

func TestParsePatchLongLines(t *testing.T) {
	overSizedContent := strings.Repeat("a", defaultDiffLineBufferSize*2)
	for _, test := range []struct {
		name, full string
		limit      int
		result     string
	}{
		{name: "below", limit: 8, full: "short", result: "short"},
		{name: "exact", limit: 8, full: "1234567", result: "1234567"},
		{name: "above", limit: 8, full: "12345678", result: "1234567"},
		{name: "multiple fragments", limit: 101, full: overSizedContent, result: overSizedContent[:100]},
		{name: "cutoff-truncate", limit: 8, full: "a🙂b🙂", result: "a🙂b"},
		{name: "cutoff-no-truncate", limit: 12, full: "a🙂b🙂", result: "a🙂b🙂"},
	} {
		for _, eol := range []string{"\n", "\r\n"} {
			t.Run(test.name+"/"+strconv.Quote(eol), func(t *testing.T) {
				patch := strings.Join([]string{
					"diff --git a/first b/first",
					"--- a/first",
					"+++ b/first",
					"@@ -1,3 +1,3 @@",
					"-" + test.full,
					"+" + test.full,
					" " + test.full,
					" short",
					"@@ -10 +10 @@",
					" next",
					"diff --git a/second b/second",
					"--- a/second", "+++ b/second",
					"@@ -1 +1 @@",
					" final",
					"",
				}, eol)
				maxLines, maxFiles := 20, 10
				diff, err := ParsePatch(t.Context(), maxLines, test.limit, maxFiles, strings.NewReader(patch))
				require.NoError(t, err)
				require.Len(t, diff.Files, 2)
				file := diff.Files[0]
				assert.False(t, file.IsIncomplete)
				assert.Equal(t, test.result != test.full, file.HasTruncatedLines)
				require.Len(t, file.Sections, 2)
				lines := file.Sections[0].Lines
				require.Len(t, lines, 5)
				for i, marker := range []string{"-", "+", " "} {
					assert.Equal(t, marker+test.result, lines[i+1].Content)
					assert.Equal(t, test.result != test.full, lines[i+1].IsTruncated)
				}
				assert.Equal(t, 2, lines[1].Match)
				assert.Equal(t, 1, lines[2].Match)
				assert.Equal(t, &DiffLine{Type: DiffLinePlain, LeftIdx: 3, RightIdx: 3, Content: " short"}, lines[4])
				assert.Equal(t, &DiffLine{Type: DiffLinePlain, LeftIdx: 10, RightIdx: 10, Content: " next"}, file.Sections[1].Lines[1])
				assert.False(t, diff.Files[1].IsIncomplete)
				assert.False(t, diff.Files[1].HasTruncatedLines)
				assert.Equal(t, &DiffLine{Type: DiffLinePlain, LeftIdx: 1, RightIdx: 1, Content: " final"}, diff.Files[1].Sections[0].Lines[1])
			})
		}
	}
}

func TestParsePatchExactLineLimit(t *testing.T) {
	for _, test := range []struct {
		name, hunk   string
		limit, lines int
		incomplete   bool
	}{
		{name: "zero", limit: 0, hunk: "@@ -1,3 +1,3 @@\n one\n two\n three\n", incomplete: true},
		{name: "one", limit: 1, lines: 1, hunk: "@@ -1,3 +1,3 @@\n one\n two\n three\n", incomplete: true},
		{name: "N plus one", limit: 2, lines: 2, hunk: "@@ -1,3 +1,3 @@\n one\n two\n three\n", incomplete: true},
		{name: "N", limit: 3, lines: 3, hunk: "@@ -1,3 +1,3 @@\n one\n two\n three\n"},
		{name: "addition", limit: 1, lines: 1, hunk: "@@ -0,0 +1 @@\n+one\n"},
		{name: "deletion", limit: 1, lines: 1, hunk: "@@ -1 +0,0 @@\n-one\n"},
		{name: "marker has no cost", limit: 1, lines: 1, hunk: "@@ -1 +1 @@\n line\n\\ No newline at end of file\n"},
		{name: "hunk at capacity", limit: 1, lines: 1, hunk: "@@ -1 +1 @@\n one\n@@ -3 +3 @@\n three\n", incomplete: true},
		{name: "long line after capacity", limit: 1, lines: 1, hunk: "@@ -0,0 +1,3 @@\n+one\n+" + strings.Repeat("x", 10000) + "\n+three\n", incomplete: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			patch := "diff --git a/file b/file\n--- a/file\n+++ b/file\n" + test.hunk
			diff, err := ParsePatch(t.Context(), test.limit, 5000, 10, strings.NewReader(patch))
			require.NoError(t, err)
			require.Len(t, diff.Files, 1)
			diffFile := diff.Files[0]
			assert.Equal(t, test.incomplete, diffFile.IsIncomplete)
			if test.limit == 0 {
				require.Len(t, diffFile.Sections, 0)
			} else {
				require.Len(t, diffFile.Sections, 1)
				assert.Len(t, diffFile.Sections[0].Lines, test.lines+1) // lines with a section
			}
		})
	}
}

func TestParsePatchNoEOL(t *testing.T) {
	const noEOL = "\\ No newline at end of file\n"
	for _, test := range []struct {
		name, hunk string
		limit      int
		want       []bool
	}{
		{name: "removed", limit: -1, hunk: "@@ -1 +1 @@\n-a\n+a\n" + noEOL, want: []bool{false, true}},
		{name: "changed", limit: -1, hunk: "@@ -1 +1 @@\n-a\n" + noEOL + "+b\n" + noEOL, want: []bool{true, true}},
		{name: "unchanged", limit: -1, hunk: "@@ -1,2 +1,2 @@\n-a\n+b\n c\n" + noEOL, want: []bool{false, false, true}},
		{name: "at limit", limit: 1, hunk: "@@ -1 +1 @@\n a\n" + noEOL, want: []bool{true}},
		{name: "skipped by limit", limit: 1, hunk: "@@ -1,2 +1,2 @@\n a\n-b\n" + noEOL + "+b\n", want: []bool{false}},
	} {
		t.Run(test.name, func(t *testing.T) {
			patch := "diff --git a/file b/file\n--- a/file\n+++ b/file\n" + test.hunk
			diff, err := ParsePatch(t.Context(), test.limit, 5000, 10, strings.NewReader(patch))
			require.NoError(t, err)
			var got []bool
			for _, line := range diff.Files[0].Sections[0].Lines[1:] {
				got = append(got, line.NoEOL)
			}
			assert.Equal(t, test.want, got)
		})
	}
}

func setupDefaultDiff() *Diff {
	return &Diff{
		Files: []*DiffFile{
			{
				Name: "README.md",
				Sections: []*DiffSection{
					{
						Lines: []*DiffLine{
							{
								LeftIdx:  4,
								RightIdx: 4,
							},
						},
					},
				},
			},
		},
	}
}

func TestDiff_LoadComments(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	for _, test := range []struct {
		showOutdated bool
		commentIDs   []int64
	}{{false, []int64{5, 4}}, {true, []int64{5, 6, 4}}} {
		t.Run(strconv.FormatBool(test.showOutdated), func(t *testing.T) {
			issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
			diff := setupDefaultDiff()
			_, err := diff.LoadComments(t.Context(), nil, "", "", true, issue, user, test.showOutdated)
			assert.NoError(t, err)
			var commentIDs []int64
			for _, comment := range diff.Files[0].Sections[0].Lines[0].Comments {
				commentIDs = append(commentIDs, comment.ID)
			}
			assert.Equal(t, test.commentIDs, commentIDs)
		})
	}
}

func TestFollowCodeRange(t *testing.T) {
	hunks := []git.FileDiffHunk{{OldStart: 4, NewCount: 2}, {OldStart: 6, OldCount: 1, NewCount: 1}, {OldStart: 8, OldCount: 2}}
	for _, c := range []struct {
		start, end, newStart, newEnd int64
		intact                       bool
	}{
		{1, 3, 1, 3, true},
		{4, 5, 6, 7, true},
		{3, 4, 3, 6, false},
		{5, 7, 7, 9, false},
		{7, 10, 9, 10, false},
		{5, 6, 0, 0, false},
		{8, 10, 0, 0, false},
	} {
		start, end, intact := followCodeRange(hunks, c.start, c.end)
		assert.Equal(t, []any{c.newStart, c.newEnd, c.intact}, []any{start, end, intact}, "range %d to %d", c.start, c.end)
	}
}

func TestDiffFile_BinarySizeChange(t *testing.T) {
	assert.Equal(t, "+1.5 KiB", (&DiffFile{IsBin: true, RightBlobSize: 1536}).BinarySizeChange())
	assert.Equal(t, "-819 B", (&DiffFile{IsBin: true, LeftBlobSize: 1219, RightBlobSize: 400}).BinarySizeChange())
	assert.Empty(t, (&DiffFile{IsBin: true, LeftBlobSize: 400, RightBlobSize: 400}).BinarySizeChange())
	assert.Empty(t, (&DiffFile{LeftBlobSize: 1, RightBlobSize: 2}).BinarySizeChange())
}

func TestDiffLine_GetLineTypeMarker(t *testing.T) {
	assert.Equal(t, "", (&DiffLine{Content: ""}).GetLineTypeMarker())
	assert.Equal(t, "+", (&DiffLine{Content: "+added line"}).GetLineTypeMarker())
	assert.Equal(t, "-", (&DiffLine{Content: "-deleted line"}).GetLineTypeMarker())
	assert.Equal(t, " ", (&DiffLine{Content: " unchanged line"}).GetLineTypeMarker())
	// for a real diff line (including hunk header) from diff output, "Content" should always have a prefix char in [" ", "+", "-"].
	// for other cases, e.g.: a diff line constructed by our code without real diff output, it is undefined behavior at the moment.
	assert.Equal(t, "", (&DiffLine{Content: "any-content"}).GetLineTypeMarker())
}

func TestGetDiffRangeWithWhitespaceBehavior(t *testing.T) {
	gitRepo, err := git.OpenRepositoryLocal(t.Context(), "../../modules/git/tests/repos/repo5_pulls")
	require.NoError(t, err)

	defer gitRepo.Close()
	for _, behavior := range []gitcmd.TrustedCmdArgs{{"-w"}, {"--ignore-space-at-eol"}, {"-b"}, nil} {
		diffs, err := GetDiffForAPI(t.Context(), gitRepo,
			&DiffOptions{
				AfterCommitID:      "d8e0bbb45f200e67d9a784ce55bd90821af45ebd",
				BeforeCommitID:     "72866af952e98d02a73003501836074b286a78f6",
				MaxLines:           setting.Git.MaxGitDiffLines,
				MaxLineCharacters:  setting.Git.MaxGitDiffLineCharacters,
				MaxFiles:           1,
				WhitespaceBehavior: behavior,
			})
		require.NoError(t, err, "Error when diff with WhitespaceBehavior=%s", behavior)
		assert.True(t, diffs.IsIncomplete)
		assert.Len(t, diffs.Files, 1)
		for _, f := range diffs.Files {
			assert.NotEmpty(t, f.Sections, "Diff file %q should have sections", f.Name)
		}
	}
}

func TestNoCrashes(t *testing.T) {
	for _, patch := range []string{"diff --git \n--- a\t\n", "diff --git \"0\n"} {
		// It shouldn't crash, so don't care about the output.
		ParsePatch(t.Context(), setting.Git.MaxGitDiffLines, setting.Git.MaxGitDiffLineCharacters, setting.Git.MaxGitDiffFiles, strings.NewReader(patch))
	}
}

func TestGeneratePatchForUnchangedLineFromReader(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		treePath     string
		line         int64
		contextLines int
		want         string
		wantErr      bool
	}{
		{
			name:         "single line with context",
			content:      "line1\nline2\nline3\nline4\nline5\n",
			treePath:     "test.txt",
			line:         3,
			contextLines: 1,
			want: `diff --git a/test.txt b/test.txt
--- a/test.txt
+++ b/test.txt
@@ -2,2 +2,2 @@
 line2
 line3
`,
		},
		{
			name:         "negative line number (left side)",
			content:      "line1\nline2\nline3\nline4\nline5\n",
			treePath:     "test.txt",
			line:         -3,
			contextLines: 1,
			want: `diff --git a/test.txt b/test.txt
--- a/test.txt
+++ b/test.txt
@@ -2,2 +2,2 @@
 line2
 line3
`,
		},
		{
			name:         "line near start of file",
			content:      "line1\nline2\nline3\n",
			treePath:     "test.txt",
			line:         2,
			contextLines: 5,
			want: `diff --git a/test.txt b/test.txt
--- a/test.txt
+++ b/test.txt
@@ -1,2 +1,2 @@
 line1
 line2
`,
		},
		{
			name:         "first line with context",
			content:      "line1\nline2\nline3\n",
			treePath:     "test.txt",
			line:         1,
			contextLines: 3,
			want: `diff --git a/test.txt b/test.txt
--- a/test.txt
+++ b/test.txt
@@ -1,1 +1,1 @@
 line1
`,
		},
		{
			name:         "zero context lines",
			content:      "line1\nline2\nline3\n",
			treePath:     "test.txt",
			line:         2,
			contextLines: 0,
			want: `diff --git a/test.txt b/test.txt
--- a/test.txt
+++ b/test.txt
@@ -2,1 +2,1 @@
 line2
`,
		},
		{
			name:         "multi-line context",
			content:      "package main\n\nfunc main() {\n  fmt.Println(\"Hello\")\n}\n",
			treePath:     "main.go",
			line:         4,
			contextLines: 2,
			want: `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -2,3 +2,3 @@
<SP>
 func main() {
   fmt.Println("Hello")
`,
		},
		{
			name:         "empty file",
			content:      "",
			treePath:     "empty.txt",
			line:         1,
			contextLines: 1,
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := strings.NewReader(tt.content)
			got, err := generatePatchForUnchangedLineFromReader(reader, tt.treePath, tt.line, tt.contextLines)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, strings.ReplaceAll(tt.want, "<SP>", " "), got)
			}
		})
	}
}

func TestCalculateHiddenCommentIDsForLine(t *testing.T) {
	tests := []struct {
		name         string
		sectionInfo  *DiffLineSectionInfo
		lineComments map[int64]issues_model.CommentList
		expected     []int64
	}{
		{
			name: "comments in hidden range",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx: 10,
				RightIdx:     20,
			},
			lineComments: map[int64]issues_model.CommentList{
				15: {{ID: 100}, {ID: 101}},
				12: {{ID: 102}},
			},
			expected: []int64{100, 101, 102},
		},
		{
			name: "comments outside hidden range",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx: 10,
				RightIdx:     20,
			},
			lineComments: map[int64]issues_model.CommentList{
				5:  {{ID: 100}},
				25: {{ID: 101}},
			},
			expected: nil,
		},
		{
			name: "negative line numbers (left side)",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx: 10,
				RightIdx:     20,
			},
			lineComments: map[int64]issues_model.CommentList{
				-15: {{ID: 100}}, // Left-side comment, should NOT be counted
				15:  {{ID: 101}}, // Right-side comment, should be counted
			},
			expected: []int64{101}, // Only right-side comment
		},
		{
			name: "boundary conditions - normal expansion (both boundaries exclusive)",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:  10,
				RightIdx:      20,
				RightHunkSize: 5, // Normal case: next section has content
			},
			lineComments: map[int64]issues_model.CommentList{
				10: {{ID: 100}}, // at LastRightIdx (visible line), should NOT be included
				20: {{ID: 101}}, // at RightIdx (visible line), should NOT be included
				11: {{ID: 102}}, // just inside range, should be included
				19: {{ID: 103}}, // just inside range, should be included
			},
			expected: []int64{102, 103},
		},
		{
			name: "boundary conditions - end of file expansion (RightIdx inclusive)",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:  54,
				RightIdx:      70,
				RightHunkSize: 0, // End of file: no more content after
			},
			lineComments: map[int64]issues_model.CommentList{
				54: {{ID: 54}}, // at LastRightIdx (visible line), should NOT be included
				70: {{ID: 70}}, // at RightIdx (last hidden line), SHOULD be included
				60: {{ID: 60}}, // inside range, should be included
			},
			expected: []int64{60, 70}, // Lines 60 and 70 are hidden
		},
		{
			name: "real-world scenario - start of file with hunk",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:  0,  // No previous visible section
				RightIdx:      26, // Line 26 is first visible line of hunk
				RightHunkSize: 9,  // Normal hunk with content
			},
			lineComments: map[int64]issues_model.CommentList{
				1:  {{ID: 1}},  // Line 1 is hidden
				26: {{ID: 26}}, // Line 26 is visible (hunk start) - should NOT be hidden
				10: {{ID: 10}}, // Line 10 is hidden
				15: {{ID: 15}}, // Line 15 is hidden
			},
			expected: []int64{1, 10, 15}, // Lines 1, 10, 15 are hidden; line 26 is visible
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line := &DiffLine{Type: DiffLineSection, SectionInfo: tt.sectionInfo}
			FillHiddenCommentIDsForDiffLine(line, tt.lineComments)
			assert.ElementsMatch(t, tt.expected, line.SectionInfo.HiddenCommentIDs)
		})
	}
}

func TestDiffLine_RenderBlobExcerptButtons(t *testing.T) {
	tests := []struct {
		name             string
		sectionInfo      *DiffLineSectionInfo
		fileNameHash     string
		data             *DiffBlobExcerptData
		expectContains   []string
		expectNotContain []string
	}{
		{
			name: "expand up button with hidden comments",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:     0,
				RightIdx:         26,
				LeftIdx:          26,
				LastLeftIdx:      0,
				LeftHunkSize:     0,
				RightHunkSize:    0,
				HiddenCommentIDs: []int64{100},
			},
			fileNameHash: "abc123",
			data: &DiffBlobExcerptData{
				BaseLink:      "/repo/blob_excerpt",
				AfterCommitID: "commit123",
				DiffStyle:     "unified",
			},
			expectContains: []string{
				"octicon-fold-up",
				"direction=up",
				"code-comment-more",
				"1 hidden comment(s)",
			},
		},
		{
			name: "expand up and down buttons with pull request",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:     10,
				RightIdx:         50,
				LeftIdx:          10,
				LastLeftIdx:      5,
				LeftHunkSize:     5,
				RightHunkSize:    5,
				HiddenCommentIDs: []int64{200, 201},
			},
			fileNameHash: "def456",
			data: &DiffBlobExcerptData{
				BaseLink:       "/repo/blob_excerpt",
				AfterCommitID:  "commit456",
				DiffStyle:      "split",
				PullIssueIndex: 42,
			},
			expectContains: []string{
				"octicon-fold-down",
				"octicon-fold-up",
				"direction=down",
				"direction=up",
				`data-hidden-comment-ids=",200,201,"`, // use leading and trailing commas to ensure exact match by CSS selector `attr*=",id,"`
				"pull_issue_index=42",
				"2 hidden comment(s)",
			},
		},
		{
			name: "no hidden comments",
			sectionInfo: &DiffLineSectionInfo{
				LastRightIdx:     10,
				RightIdx:         20,
				LeftIdx:          10,
				LastLeftIdx:      5,
				LeftHunkSize:     5,
				RightHunkSize:    5,
				HiddenCommentIDs: nil,
			},
			fileNameHash: "ghi789",
			data: &DiffBlobExcerptData{
				BaseLink:      "/repo/blob_excerpt",
				AfterCommitID: "commit789",
			},
			expectContains: []string{
				"code-expander-button",
			},
			expectNotContain: []string{
				"code-comment-more",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := (&DiffLine{Type: DiffLineSection, SectionInfo: tt.sectionInfo}).RenderBlobExcerptButtons(tt.fileNameHash, tt.data)
			resultStr := string(result)

			for _, expected := range tt.expectContains {
				assert.Contains(t, resultStr, expected, "Expected to contain: %s", expected)
			}

			for _, notExpected := range tt.expectNotContain {
				assert.NotContains(t, resultStr, notExpected, "Expected NOT to contain: %s", notExpected)
			}
		})
	}
}

func TestDiffLine_GetExpandDirection(t *testing.T) {
	cases := []struct {
		name      string
		diffLine  *DiffLine
		direction string
	}{
		{
			name:      "NotSectionLine",
			diffLine:  &DiffLine{Type: DiffLineAdd, SectionInfo: &DiffLineSectionInfo{}},
			direction: "",
		},
		{
			name:      "NilSectionInfo",
			diffLine:  &DiffLine{Type: DiffLineSection, SectionInfo: nil},
			direction: "",
		},
		{
			name: "NoHiddenLines",
			// last block stops at line 100, next block starts at line 101, so no hidden lines, no expansion.
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx: 100,
					LastLeftIdx:  100,
					RightIdx:     101,
					LeftIdx:      101,
				},
			},
			direction: "",
		},
		{
			name: "FileHead",
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx: 0, // LastXxxIdx = 0 means this is the first section in the file.
					LastLeftIdx:  0,
					RightIdx:     1,
					LeftIdx:      1,
				},
			},
			direction: "",
		},
		{
			name: "FileHeadHiddenLines",
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx: 0,
					LastLeftIdx:  0,
					RightIdx:     101,
					LeftIdx:      101,
				},
			},
			direction: "up",
		},
		{
			name: "HiddenSingleHunk",
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx:  100,
					LastLeftIdx:   100,
					RightIdx:      102,
					LeftIdx:       102,
					RightHunkSize: 1234, // non-zero dummy value
					LeftHunkSize:  5678, // non-zero dummy value
				},
			},
			direction: "single",
		},
		{
			name: "HiddenSingleFullHunk",
			// the hidden lines can exactly fit into one hunk
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx:  100,
					LastLeftIdx:   100,
					RightIdx:      100 + BlobExcerptChunkSize + 1,
					LeftIdx:       100 + BlobExcerptChunkSize + 1,
					RightHunkSize: 1234, // non-zero dummy value
					LeftHunkSize:  5678, // non-zero dummy value
				},
			},
			direction: "single",
		},
		{
			name: "HiddenUpDownHunks",
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx:  100,
					LastLeftIdx:   100,
					RightIdx:      100 + BlobExcerptChunkSize + 2,
					LeftIdx:       100 + BlobExcerptChunkSize + 2,
					RightHunkSize: 1234, // non-zero dummy value
					LeftHunkSize:  5678, // non-zero dummy value
				},
			},
			direction: "updown",
		},
		{
			name: "FileTail",
			diffLine: &DiffLine{
				Type: DiffLineSection,
				SectionInfo: &DiffLineSectionInfo{
					LastRightIdx:  100,
					LastLeftIdx:   100,
					RightIdx:      102,
					LeftIdx:       102,
					RightHunkSize: 0,
					LeftHunkSize:  0,
				},
			},
			direction: "down",
		},
	}
	for _, c := range cases {
		assert.Equal(t, c.direction, c.diffLine.GetExpandDirection(), "case %s expected direction: %s", c.name, c.direction)
	}
}

func TestDiffSection_GetComputedInlineDiffFor(t *testing.T) {
	t.Run("Section", func(t *testing.T) {
		diffLine := &DiffLine{Type: DiffLineSection, Content: "@@ -1,3 +1,3 @@ func \u202ename() <b>"}
		diffInline := (&DiffSection{}).GetComputedInlineDiffFor(diffLine, translation.MockLocale{})
		assert.True(t, diffInline.EscapeStatus.Escaped)
		assert.Equal(t, `@@ -1,3 +1,3 @@ func <span class="escaped-code-point" data-escaped="[U+202E]"><span class="char">`+"\u202e"+`</span></span>name() &lt;b&gt;`, string(diffInline.Content))
	})
	t.Run("ShortLineUseHighlight", func(t *testing.T) {
		diffFile := &DiffFile{}
		diffFile.highlightedRightLines.value = map[int]template.HTML{0: "highlighted short line"}
		diffLine := &DiffLine{Type: DiffLinePlain, RightIdx: 1, Content: " short line", IsTruncated: false}
		inline := newDiffSectionForDiffFile(diffFile).GetComputedInlineDiffFor(diffLine, translation.MockLocale{})
		assert.Equal(t, template.HTML("highlighted short line"), inline.Content)
		assert.False(t, inline.IsTruncated)
	})
	t.Run("LongLineTruncated", func(t *testing.T) {
		diffFile := &DiffFile{}
		diffFile.highlightedRightLines.value = map[int]template.HTML{0: "highlighted line"}
		diffLine := &DiffLine{Type: DiffLinePlain, RightIdx: 1, Content: " truncated line", IsTruncated: true}
		inline := newDiffSectionForDiffFile(diffFile).GetComputedInlineDiffFor(diffLine, translation.MockLocale{})
		assert.Equal(t, template.HTML(`truncated line<span class="ui label diff-line-truncated">repo.diff.line_truncated</span>`), inline.Content)
		assert.True(t, inline.IsTruncated)
	})
}

func TestHighlightCodeLines(t *testing.T) {
	highlightLines := func(name string, lines []*DiffLine, content string) map[int]template.HTML {
		return highlightCodeLinesForDiffFile(&DiffFile{
			Name:     name,
			Sections: []*DiffSection{{Lines: lines}},
		}, true, []byte(content))
	}
	t.Run("CharsetDetecting", func(t *testing.T) {
		ret := highlightLines("a.c", []*DiffLine{{LeftIdx: 1}}, "// abc\xcc def\xcd") // ISO-8859-1 bytes
		assert.Equal(t, "<span class=\"c1\">// abcÌ defÍ\n</span>", string(ret[0]))
	})

	t.Run("LeftLines", func(t *testing.T) {
		const nl = "\n"
		ret := highlightLines("a.c", []*DiffLine{{LeftIdx: 1}, {LeftIdx: 2}, {LeftIdx: 3}}, "a\nb\n")
		assert.Equal(t, map[int]template.HTML{
			0: `<span class="n">a</span>` + nl,
			1: `<span class="n">b</span>` + nl,
		}, ret)
	})
	t.Run("CharCR", func(t *testing.T) {
		ret := highlightLines("a.txt", []*DiffLine{{LeftIdx: 1}, {LeftIdx: 2}}, "a\rb\r\nc")
		assert.Equal(t, "a␍b\n", string(ret[0]))
		assert.Equal(t, `c`, string(ret[1]))
	})

	t.Run("LongLineTruncated", func(t *testing.T) {
		ret := highlightLines("a.c", []*DiffLine{{LeftIdx: 1, IsTruncated: true}}, "// anything")
		assert.Empty(t, ret)
	})
	t.Run("MultilineContext", func(t *testing.T) {
		ret := highlightLines("a.c", []*DiffLine{{LeftIdx: 2}}, "/*\ninside\n*/\n")
		assert.Equal(t, map[int]template.HTML{1: `<span class="cm">inside` + "\n</span>"}, ret)
	})
}

func TestLegacyViewedFiles(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo, err := git.ForceFastImportWithInit(ctx, t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/base", Files: []git.FastImportFile{{Path: "a", Content: "old"}}},
		{Ref: "refs/heads/feature", From: ":1", Files: []git.FastImportFile{{Path: "a", Content: "reviewed"}, {Path: "b", Content: "new"}}},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	baseTip, err := gitRepo.GetRefCommitID(ctx, "refs/heads/base")
	require.NoError(t, err)
	head, err := gitRepo.GetRefCommitID(ctx, "refs/heads/feature")
	require.NoError(t, err)
	pr := &issues_model.PullRequest{ID: 7, BaseRepoID: 1, BaseBranch: "legacy-base"}
	issue := &issues_model.Issue{ID: 99, CreatedUnix: 20, PullRequest: pr}
	_, err = db.GetEngine(ctx).NoAutoTime().Insert(&git_model.Branch{RepoID: 1, Name: pr.BaseBranch, CommitID: baseTip, UpdatedUnix: 10})
	require.NoError(t, err)
	_, err = db.GetEngine(ctx).NoAutoTime().Insert(&pull_model.ReviewState{
		UserID: 2, PullID: pr.ID, CommitSHA: baseTip, UpdatedUnix: 30,
		UpdatedFiles: map[string]pull_model.ViewedState{"b": pull_model.Viewed},
	})
	require.NoError(t, err)
	legacy := &pull_model.ReviewState{UserID: 2, PullID: pr.ID, CommitSHA: head, UpdatedFiles: map[string]pull_model.ViewedState{
		"a": pull_model.Viewed, "b": pull_model.Unviewed, "gone": pull_model.Viewed,
	}}
	require.NoError(t, db.Insert(ctx, legacy))
	files, err := GetViewedFiles(ctx, gitRepo, issue, 2, baseTip)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "a", files[0].Path)
	assert.Equal(t, legacy.UpdatedUnix, files[0].UpdatedUnix)
	review := NewDiffReview(&Diff{}, files)
	_, err = GetPullDiffTree(ctx, gitRepo, &DiffCommonOptions{BeforeCommitID: baseTip, AfterCommitID: head}, review)
	require.NoError(t, err)
	assert.Equal(t, pull_model.Viewed, review.ViewedFiles["a"])

	require.NoError(t, pull_model.SetFileViewed(ctx, files[0], false))
	require.NoError(t, legacy.Migrate(ctx, files)) // concurrent request with a stale snapshot
	pending, err := pull_model.GetLegacyReview(ctx, 2, pr.ID)
	require.NoError(t, err)
	assert.Nil(t, pending)
	files, err = GetViewedFiles(ctx, gitRepo, issue, 2, baseTip)
	require.NoError(t, err)
	assert.Empty(t, files)

	legacy.ID, legacy.UserID = 0, 3
	require.NoError(t, db.Insert(ctx, legacy))
	issue.CreatedUnix = 5 // the base branch moved after this PR was opened
	files, err = GetViewedFiles(ctx, gitRepo, issue, 3, baseTip)
	require.NoError(t, err)
	assert.Empty(t, files)

	issue.CreatedUnix = 20
	legacy.ID, legacy.UserID = 0, 4
	require.NoError(t, db.Insert(ctx, legacy))
	require.NoError(t, db.Insert(ctx, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeChangeTargetBranch}))
	files, err = GetViewedFiles(ctx, gitRepo, issue, 4, baseTip)
	require.NoError(t, err)
	assert.Empty(t, files)
	retained := unittest.AssertExistsAndLoadBean(t, &pull_model.ReviewState{ID: legacy.ID})
	assert.Equal(t, legacy.UpdatedFiles, retained.UpdatedFiles)
}

func TestDiffReviewAfterRebase(t *testing.T) {
	ctx := t.Context()
	changes := []git.FastImportFile{{Path: "absorbed", Content: "upstream"}, {Path: "changed", Content: "head"}, {Path: "same", Content: "same"}}
	repo, err := git.ForceFastImportWithInit(ctx, t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/base", Files: []git.FastImportFile{{Path: "changed", Content: "old"}}},
		{Ref: "refs/heads/head", From: ":1", Files: changes},
		{Ref: "refs/heads/next", From: ":1", Files: []git.FastImportFile{changes[0], {Path: "changed", Content: "new base"}}},
		{Ref: "refs/heads/rebased", From: ":3", Files: changes},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	original, err := GetDiffTree(ctx, gitRepo, false, "base", "head")
	require.NoError(t, err)
	require.Len(t, original.Files, 3)
	var viewed []pull_model.ReviewViewedFile
	for _, file := range original.Files {
		viewed = append(viewed, pull_model.ReviewViewedFile{Path: file.HeadPath, DiffHash: file.reviewHash()})
	}

	// Only the first file is rendered, but the second still counts towards progress.
	defer test.MockVariableValue(&maxDiffTreeFiles, 1)()
	changed := &DiffFile{Name: "changed"}
	review := NewDiffReview(&Diff{Files: []*DiffFile{changed}}, viewed)
	tree, err := GetPullDiffTree(ctx, gitRepo, &DiffCommonOptions{BeforeCommitID: "next", AfterCommitID: "rebased"}, review)
	require.NoError(t, err)
	assert.True(t, tree.IsTruncated)
	assert.True(t, changed.HasChangedSinceLastReview)
	assert.False(t, changed.IsViewed)
	assert.Equal(t, map[string]pull_model.ViewedState{"same": pull_model.Viewed}, review.ViewedFiles)
}

func TestDiffReview(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	original := DiffTreeRecord{HeadPath: "a", BasePath: "a", BaseBlobID: "old", HeadBlobID: "new", BaseMode: git.EntryModeBlob, HeadMode: git.EntryModeBlob}
	mark := pull_model.ReviewViewedFile{UserID: 2, PullID: 7, Path: "a", DiffHash: original.reviewHash()}
	require.NoError(t, pull_model.SetFileViewed(ctx, mark, true))
	require.NoError(t, pull_model.SetFileViewed(ctx, mark, true))
	viewed, err := pull_model.GetViewedFiles(ctx, 2, 7)
	require.NoError(t, err)
	require.Len(t, viewed, 1)
	for _, change := range []func(*DiffTreeRecord){
		func(f *DiffTreeRecord) { f.HeadBlobID = "other" },
		func(f *DiffTreeRecord) { f.BasePath = "other" },
		func(f *DiffTreeRecord) { f.HeadMode = git.EntryModeSymlink },
	} {
		current := original
		change(&current)
		file := &DiffFile{Name: "a"}
		review := NewDiffReview(&Diff{Files: []*DiffFile{file}}, viewed)
		review.apply(&current)
		assert.Empty(t, review.ViewedFiles)
		assert.False(t, file.IsViewed)
		assert.True(t, file.HasChangedSinceLastReview)
	}
	other := mark
	other.DiffHash = (&DiffTreeRecord{HeadPath: "a", HeadBlobID: "other"}).reviewHash()
	require.NoError(t, pull_model.SetFileViewed(ctx, other, true))
	require.NoError(t, pull_model.SetFileViewed(ctx, other, false))
	viewed, err = pull_model.GetViewedFiles(ctx, 2, 7)
	require.NoError(t, err)
	require.Len(t, viewed, 1)
	review := NewDiffReview(&Diff{}, viewed)
	review.apply(&DiffTreeRecord{HeadPath: "b"})
	assert.Empty(t, review.ViewedFiles)
	review.apply(&original)
	assert.Equal(t, pull_model.Viewed, review.ViewedFiles["a"])
}

func TestGetDiffShortStatWithOptions(t *testing.T) {
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/base", Files: []git.FastImportFile{
			{Path: "real.txt", Content: "a1\na2\n"},
			{Path: "whitespace.txt", Content: "b\n"},
		}},
		{Ref: "refs/heads/head", Files: []git.FastImportFile{
			{Path: "real.txt", Content: "A1\nA2\nA3\n"},
			{Path: "whitespace.txt", Content: "b   \n"},
		}},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()
	t.Run("NoParent", func(t *testing.T) {
		stat, err := GetDiffShortStat(t.Context(), gitRepo, &DiffCommonOptions{AfterCommitID: "refs/heads/head"})
		require.NoError(t, err)
		assert.Equal(t, &DiffShortStat{NumFiles: 2, TotalAddition: 4, TotalDeletion: 0}, stat)
	})
	diffOptions := DiffCommonOptions{BeforeCommitID: "refs/heads/base", AfterCommitID: "refs/heads/head"}
	t.Run("NormalDiff", func(t *testing.T) {
		stat, err := GetDiffShortStat(t.Context(), gitRepo, &diffOptions)
		require.NoError(t, err)
		assert.Equal(t, &DiffShortStat{NumFiles: 2, TotalAddition: 4, TotalDeletion: 3}, stat)
	})
	t.Run("IgnoreSpace", func(t *testing.T) {
		diffOptions.WhitespaceBehavior = GetWhitespaceFlag("ignore-all")
		tree, err := GetPullDiffTree(t.Context(), gitRepo, &diffOptions, nil)
		require.NoError(t, err)
		require.Len(t, tree.Files, 1)
		assert.Equal(t, "real.txt", tree.Files[0].HeadPath)
		stat, err := GetDiffShortStat(t.Context(), gitRepo, &diffOptions)
		require.NoError(t, err)
		assert.Equal(t, &DiffShortStat{NumFiles: 1, TotalAddition: 3, TotalDeletion: 2}, stat)
	})
}
