// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"archive/zip"
	"bytes"
	"strconv"
	"strings"
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/typesniffer"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewArtifactPreviewList(t *testing.T) {
	paths := []string{"b.txt", "a.txt", "b.txt"}
	assert.Equal(t, artifactPreviewList{paths: []string{"a.txt", "b.txt"}}, newArtifactPreviewList(paths))

	paths = make([]string, artifactPreviewMaxFiles+10)
	for i := range paths {
		paths[i] = "file-" + strconv.Itoa(i)
	}
	list := newArtifactPreviewList(paths)
	assert.True(t, list.truncated)
	assert.Len(t, list.paths, artifactPreviewMaxFiles)
	paths[0] = "changed"
	assert.Equal(t, "file-0", list.paths[0])
}

func TestBuildArtifactPreviewFiles(t *testing.T) {
	files := buildArtifactPreviewFiles([]string{"README.md", "report/assets/chart.svg", "report/index.html"}, "report/index.html", "/preview/")
	assert.Equal(t, []ArtifactPreviewFile{
		{Path: "README.md", Name: "README.md", Link: "/preview/README.md"},
		{Path: "report", Name: "report"},
		{Path: "report/assets", Name: "assets", Depth: 1},
		{Path: "report/assets/chart.svg", Name: "chart.svg", Link: "/preview/report/assets/chart.svg", Depth: 2},
		{Path: "report/index.html", Name: "index.html", Link: "/preview/report/index.html", Depth: 1, Selected: true},
	}, files)
}

func TestArtifactPreviewContentType(t *testing.T) {
	sniffedText := typesniffer.FromContentType("text/plain; charset=utf-8")
	assert.Equal(t, "text/html; charset=utf-8", artifactPreviewContentType("index.HTM", sniffedText))
	assert.Equal(t, "text/css; charset=utf-8", artifactPreviewContentType("style.css", sniffedText))
	assert.Equal(t, "text/javascript; charset=utf-8", artifactPreviewContentType("script.mjs", sniffedText))
	assert.Equal(t, "text/plain; charset=utf-8", artifactPreviewContentType("output.txt", sniffedText))
	assert.Equal(t, "image/png", artifactPreviewContentType("image.txt", typesniffer.FromContentType("image/png")))
}

func TestIsArtifactPreviewSizeAllowed(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.ArtifactPreviewMaxSize, int64(-1))()
	assert.True(t, isArtifactPreviewSizeAllowed(1<<40))

	setting.Actions.ArtifactPreviewMaxSize = 0
	assert.False(t, isArtifactPreviewSizeAllowed(0))

	setting.Actions.ArtifactPreviewMaxSize = 10
	assert.True(t, isArtifactPreviewSizeAllowed(10))
	assert.False(t, isArtifactPreviewSizeAllowed(11))
}

func TestInsertArtifactPreviewHelperScript(t *testing.T) {
	cases := []struct {
		in            string
		before, after string
	}{
		{
			in:     "any",
			before: "",
			after:  "any",
		},
		{
			in:     "<Head >any</head>",
			before: "<Head >",
			after:  "any</head>",
		},
		{
			in:     "any<Body >",
			before: "any<head>",
			after:  "</head><Body >",
		},
		{
			in:     "<Html >any</html>",
			before: "<Html ><head>",
			after:  "</head>any</html>",
		},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			out := string(insertArtifactPreviewHelperScript([]byte(c.in)))
			out, ok := strings.CutPrefix(out, c.before)
			assert.True(t, ok, "expect prefix %q for input %q", c.before, c.in)
			out, ok = strings.CutSuffix(out, c.after)
			assert.True(t, ok, "expect suffix %q for input %q", c.after, c.in)
			assert.True(t, strings.HasPrefix(out, "<script "))
			assert.True(t, strings.HasSuffix(out, "</script>"))
		})
	}
}

type countedPreviewStorage struct {
	storage.ObjectStorage
	opens int
}

func (s *countedPreviewStorage) Open(path string) (storage.Object, error) {
	s.opens++
	return s.ObjectStorage.Open(path)
}

func TestArtifactPreviewCacheReplacementSameSecond(t *testing.T) {
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	counted := &countedPreviewStorage{ObjectStorage: st}
	defer test.MockVariableValue(&storage.ActionsArtifacts, storage.ObjectStorage(counted))()
	makeZip := func(path, name string) int64 {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte("same size content"))
		require.NoError(t, err)
		require.NoError(t, w.Close())
		n, err := st.Save(path, bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		return n
	}
	oldSize := makeZip("old-generation", "old.txt")
	newSize := makeZip("new-generation", "new.txt")
	require.Equal(t, oldSize, newSize)
	art := &actions_model.ActionArtifact{ID: 87654321, StoragePath: "old-generation", ArtifactPath: "archive.zip", FileSize: oldSize, UpdatedUnix: timeutil.TimeStamp(1000000000)}
	first, err := listPreviewForV4Artifact(art)
	require.NoError(t, err)
	require.Equal(t, []string{"old.txt"}, first.paths)
	_, err = listPreviewForV4Artifact(art)
	require.NoError(t, err)
	require.Equal(t, 1, counted.opens)
	art.StoragePath = "new-generation"
	art.FileSize = newSize
	second, err := listPreviewForV4Artifact(art)
	require.NoError(t, err)
	require.Equal(t, []string{"new.txt"}, second.paths)
	_, err = listPreviewForV4Artifact(art)
	require.NoError(t, err)
	require.Equal(t, 2, counted.opens)
}
