// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package files

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/require"
)

func toUTF16LE(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func TestWriteRepoObjectForModifyGitAttributes(t *testing.T) {
	if !git.DefaultFeatures().CheckVersionAtLeast("2.43") {
		t.Skip("git >= 2.43 is required to read attributes from a tree")
	}
	ctx := t.Context()

	// worktree repo, used as the `git add` reference oracle only
	worktreeDir := t.TempDir()
	require.NoError(t, git.InitRepositoryLocal(ctx, worktreeDir, false, git.Sha1ObjectFormat.Name(), "main"))
	attrContent := "*.xml text working-tree-encoding=UTF-16LE eol=crlf\n" +
		"*.bin filter=lfs diff=lfs merge=lfs -text\n" +
		"*.txt -text\n"
	require.NoError(t, os.WriteFile(filepath.Join(worktreeDir, ".gitattributes"), []byte(attrContent), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(worktreeDir, "test.xml"), toUTF16LE("<?xml version=\"1.0\"?>\r\n<root/>\r\n"), 0o644))
	require.NoError(t, gitcmd.NewCommand("add", ".gitattributes", "test.xml").WithDir(worktreeDir).RunWithStderr(ctx))
	require.NoError(t, gitcmd.NewCommand("commit", "-m", "init").
		AddConfig("user.name", "Gitea").AddConfig("user.email", "gitea@example.com").
		WithDir(worktreeDir).RunWithStderr(ctx))

	// production shape: a bare clone has no worktree, so attributes can only come from attr.tree
	bareDir := filepath.Join(t.TempDir(), "repo.git")
	require.NoError(t, gitcmd.NewCommand("clone", "--bare", "--shared", "-b", "main").
		AddDynamicArguments(worktreeDir, bareDir).WithDir(filepath.Dir(bareDir)).RunWithStderr(ctx))
	// make a filter run observable, so passing an lfs path to hash-object cannot go unnoticed
	require.NoError(t, gitcmd.NewCommand("config", "filter.lfs.clean", "tr a-z A-Z").WithDir(bareDir).RunWithStderr(ctx))

	bareRepo, err := git.OpenRepositoryLocal(ctx, bareDir)
	require.NoError(t, err)
	defer bareRepo.Close()

	tmpRepo := &TemporaryUploadRepository{
		repo:    &repo_model.Repository{Name: "attr-repo", OwnerName: "test-owner"},
		gitRepo: bareRepo,
	}
	require.NoError(t, tmpRepo.SetDefaultIndex(ctx))

	newChange := func(op, treePath string, content []byte) *ChangeRepoFile {
		return &ChangeRepoFile{
			Operation:     op,
			TreePath:      treePath,
			ContentReader: bytes.NewReader(content),
			Options:       &RepoFileOptions{treePath: treePath},
		}
	}
	storedContent := func(t *testing.T, objectHash string) string {
		t.Helper()
		blob, err := bareRepo.GetBlob(objectHash)
		require.NoError(t, err)
		content, err := blob.GetBlobContent(ctx, 1024)
		require.NoError(t, err)
		return content
	}
	rawObjectHash := func(t *testing.T, content []byte) string {
		t.Helper()
		stdout, _, err := gitcmd.NewCommand("hash-object", "--stdin").WithDir(bareDir).WithStdinBytes(content).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	// hash the content as if it were added at treePath, i.e. with the clean filters applied
	filteredObjectHash := func(t *testing.T, treePath string, content []byte) string {
		t.Helper()
		stdout, _, err := gitcmd.NewCommand("hash-object", "--stdin").
			AddConfig("attr.tree", "HEAD").AddOptionFormat("--path=%s", treePath).
			WithDir(bareDir).WithStdinBytes(content).RunStdString(ctx)
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}

	t.Run("UploadAppliesWorkingTreeEncoding", func(t *testing.T) {
		uploaded := toUTF16LE("<?xml version=\"1.0\"?>\r\n<root><a/></root>\r\n")
		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("upload", "test.xml", uploaded))
		require.NoError(t, err)
		require.Equal(t, "<?xml version=\"1.0\"?>\n<root><a/></root>\n", storedContent(t, ret.ObjectHash))

		// the same bytes stored by `git add` must produce the same object
		require.NoError(t, os.WriteFile(filepath.Join(worktreeDir, "expected.xml"), uploaded, 0o644))
		require.NoError(t, gitcmd.NewCommand("add", "expected.xml").WithDir(worktreeDir).RunWithStderr(ctx))
		stdout, _, err := gitcmd.NewCommand("ls-files", "-s", "expected.xml").WithDir(worktreeDir).RunStdString(ctx)
		require.NoError(t, err)
		require.Equal(t, strings.Fields(stdout)[1], ret.ObjectHash)
	})

	t.Run("UploadWithoutAttributesKeepsBytes", func(t *testing.T) {
		content := []byte("plain\r\ntext\r\n")
		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("upload", "notes.md", content))
		require.NoError(t, err)
		require.Equal(t, rawObjectHash(t, content), ret.ObjectHash)
		require.Equal(t, string(content), storedContent(t, ret.ObjectHash))
	})

	t.Run("UploadHonorsNegativeTextAttribute", func(t *testing.T) {
		content := []byte("keep\r\nthis\r\n")
		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("upload", "notes.txt", content))
		require.NoError(t, err)
		require.Equal(t, string(content), storedContent(t, ret.ObjectHash))
	})

	t.Run("EditorSaveKeepsText", func(t *testing.T) {
		content := []byte("<?xml version=\"1.0\"?>\n<root/>\n")
		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("update", "test.xml", content))
		require.NoError(t, err)
		require.Equal(t, rawObjectHash(t, content), ret.ObjectHash)
	})

	t.Run("UploadLFSKeepsPointerHandling", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, true)()
		content := []byte("binary\x00content")
		require.NotEqual(t, rawObjectHash(t, content), filteredObjectHash(t, "data.bin", content),
			"an observable lfs filter is required to detect double processing")

		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("upload", "data.bin", content))
		require.NoError(t, err)
		require.NotNil(t, ret.LfsContent)
		defer ret.LfsContent.Close()
		require.Equal(t, rawObjectHash(t, []byte(ret.LfsPointer.StringContent())), ret.ObjectHash)
	})

	t.Run("UploadLFSWithoutServerKeepsRawBytes", func(t *testing.T) {
		defer test.MockVariableValue(&setting.LFS.StartServer, false)()
		content := []byte("binary\x00content")
		ret, err := writeRepoObjectForModify(ctx, tmpRepo, newChange("upload", "data.bin", content))
		require.NoError(t, err)
		require.Nil(t, ret.LfsContent)
		require.Equal(t, rawObjectHash(t, content), ret.ObjectHash)
	})
}
