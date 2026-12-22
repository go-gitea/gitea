// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/private"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Signatures by the GPG key of user "abcde" in the gpg_key fixtures
const sigVerify = `-----BEGIN PGP SIGNATURE-----

iQGzBAABCAAdFiEEaPwZHLz+9H50Ar9esVQxZCYpuCYFAmTrZIcACgkQsVQxZCYp
uCaCuQv/RxtvnUTu/5hcSHNrvxzbrzGRukoggvprpIuTwNOTW6aqWK4X8Gn33gni
tRW1V+Yah2mT6Q+oIuKkNP0JLM3CljFXObBuAZNV8cXopjSgxsBEbzz+BQP43IPJ
6toRa0EMBP2sEIF0YtMFi5fr8HTT7CleD8YqDhEGED4zCPpysa0bj6M9bwDx6W92
1qoNJ5T9PngpdEzZP2tndAoOvi/zoOUBQIpqfoJunAZgzoKjCpUx6FcS7D+id53l
rrNLFDzCAlJeoPjmXrHCEz8qaIa823ZaFBLtVUY8YI4xIxBtvQSx6fUqDYLAN0r1
bKhL/4LFbs3NRSicTpvVZKu7Q2mt+e51Uc30vYisAk2CyLVOF2mBaVpPoEAWrx3T
T/cRbg92/Cllc1WmXF5W/YoLYjBAERkXUpf16RRqJg8f6YMRCvRfnhfZhAw0Q6Xm
EUPS5clFVdCtlyEzGQswnnEDuVeDnFivJ29nwUFc1mhrIYaJIEjhf0JsZKSaFtfy
QZIyM4PP
=NVyp
-----END PGP SIGNATURE-----`

const sigVerify2 = `-----BEGIN PGP SIGNATURE-----

iQGzBAABCAAdFiEEaPwZHLz+9H50Ar9esVQxZCYpuCYFAmTrZJsACgkQsVQxZCYp
uCY0NAwArEDUHWegXFWTXDmKyFRCfOQx/ghnstTlNKo41VQhqQlKs1HaUklz7cYQ
bQNQ3kCnr/3r0UcF8Ym3PVKNM/3W1h4a68gTXaypH0Ii40lv0mS8FRcQ/FFU8LNM
hfDxNotnRs4yCSH9+j4CBrAbkHwiy2dQlIZ+ENb/BF8PJizVKM0xkX8Z2krlER5c
gV39AstRb2LT88BB6FvMDUNAILZ3AqTjxsPjH1y3zTRvGzvB5yXa7ye8jJdVlk75
4LRXTONTDpcfqzjPwXQOo60Z/k6ziLVVgLCci6UXfUh8dJD2UMIsCXxwNXLsWLeq
kfm9B70EuEZ7mEVzu/1UZ2zVrWjWqSsO3joK8PIq6XW32GcxJTVv9bGZN9ENj10D
i34laa6fIcAO7NFGevIfVCz1or63UMN2FrAZvd82N/irdtOQPe7fi2hb4BNIZFsH
VOk0TNZF28/Q6xK7XOv/GLkiELPS7boczhr+VGRPS3+1kTT9+aMk1RzCE+/heRDv
emfGU4lV
=nflp
-----END PGP SIGNATURE-----`

const sigVerifyBranch = `-----BEGIN PGP SIGNATURE-----

iQGzBAABCAAdFiEEaPwZHLz+9H50Ar9esVQxZCYpuCYFAmTrZrcACgkQsVQxZCYp
uCYMngwAqk050whBVQXWy1jWLiHJ/75LJGApi9WdjWiV2lhIwP0wNRW6oqRbBVix
U5LMxwd4/61bxZSqB+oAcVuBk8inS5wQP39xwLkS1OgJ8C5SaWsWVX0NSXD5omQd
hGxg1CGpZfqkwohPOHtOilRFvwoCf8tCSryFoDeSHacLtuQACntzHN5vCD6D0fim
TMydqWCOQKCg3T/ySp1YukNugnSNGIMWbAi5NZwlOW6yk2Dl9do7SRgzxDgs5pIL
HzEM4sr3t/hKZ4GTX2eSa4QMyhhFg0nc8U3NpNmsSGd/9DlITYtkgIwc7+X9VAXx
f/Fv/HV0vC69GXaIgbbSMXq6qMnpjCQOdWxsRII/woVsIZV6ZokhIm/DjHN5uEvu
MuEzbsYRbR8qqYE8eYJhGU8x+t7rFv2NY7Wk02Hethve3gIT6A2xOYuP/g9/6LRB
s6yjlucLwndxflNu2b0hD/MqoFqyYzmttI/AtBtDciqXTvwl682M3iDX+h316tx5
MUE0bUwx
=XYYP
-----END PGP SIGNATURE-----`

const sigVerifyBranch2 = `-----BEGIN PGP SIGNATURE-----

iQGzBAABCAAdFiEEaPwZHLz+9H50Ar9esVQxZCYpuCYFAmTrZtAACgkQsVQxZCYp
uCafnwv7BlNoEJM/wsHdNc7cszXOhKjECLxgsCQSrye7dojwM+PKrjg1V4MhgCAm
hJuUkvNtMnzRbGHoQtId26+zbMKJs4tfWwDhe+c6W5GE5eeccmidd5WXmR19Hj+f
UtsqWBADYJkLculoyV0idCAQywjIo320KiuYyh6xWlatadR74JPyB0bVxGgIFzk7
1dmclMuecZj5h3kPjrcuFmgEBf+UuUxVmk7kHWqABsUSv8CGIdV4R9kqThoPHjEW
yzzlxfIrLFB72S4Yug1BCYGGdIjrodu6ZEHZe29Wc65cuXL+yDTBl+UQY7XLi1lU
9azB4WqTyA+8trllTPMlZTolUhzdPJglTuKoMgbiCx1QHd5aoujOf0xEmmFNdLZN
v+Hf5ki3KD2bR+VYqF2cJr5te7xDfchMvcTEWtPqlAcMuCxPk9LU8btyAxAw/Pb5
DYMOw8YC3pW3KjAodqg5nQzKJnc94rp7bMzTlzT8nux8ww+2jcHb4HXI0ryVaWZE
iDGqMbzJ
=ODwU
-----END PGP SIGNATURE-----`

// createVerificationRepo writes the commit objects verbatim, "git fast-import" only keeps signatures since git 2.50
func createVerificationRepo(t *testing.T) *git.Repository {
	dir := t.TempDir()
	require.NoError(t, git.InitRepositoryLocal(t.Context(), dir, true, git.Sha1ObjectFormat.Name(), "main"))
	run := func(cmd *gitcmd.Command, stdin string) string {
		stdout, _, err := cmd.WithDir(dir).WithStdinBytes(stdin).RunStdString(t.Context())
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	blob := func(content string) string {
		return run(gitcmd.NewCommand("hash-object", "-w", "--stdin"), content)
	}
	// tree has the files a.txt, b.txt, ... with the given contents
	tree := func(contents ...string) string {
		var sb strings.Builder
		for i, content := range contents {
			fmt.Fprintf(&sb, "100644 blob %s\t%c.txt\n", blob(content), 'a'+i)
		}
		return run(gitcmd.NewCommand("mktree"), sb.String())
	}
	commit := func(treeID, parentID string, unix int64, signature, message string) string {
		var sb strings.Builder
		fmt.Fprintf(&sb, "tree %s\n", treeID)
		if parentID != "" {
			fmt.Fprintf(&sb, "parent %s\n", parentID)
		}
		fmt.Fprintf(&sb, "author abcde <abcde@gitea.com> %d +0800\ncommitter abcde <abcde@gitea.com> %d +0800\n", unix, unix)
		if signature != "" {
			fmt.Fprintf(&sb, "gpgsig %s\n", strings.ReplaceAll(signature, "\n", "\n "))
		}
		fmt.Fprintf(&sb, "\n%s\n", message)
		return run(gitcmd.NewCommand("hash-object", "-w", "--stdin", "-t", "commit"), sb.String())
	}

	const v, u = "verify\n", "unverify\n"
	unverified := commit(tree(""), "", 1693148179, "", "main unVerify")
	unverified2 := commit(tree("", ""), unverified, 1693148245, "", "main unVerify2")
	verified := commit(tree("", "", ""), unverified2, 1693148295, sigVerify, "verify")
	verified2 := commit(tree("", "", "", ""), verified, 1693148315, sigVerify2, "verify2")
	verifiedBranch := commit(tree(v, "", "", ""), verified2, 1693148855, sigVerifyBranch, "verify-branch")
	verifiedBranch2 := commit(tree(v, v, "", ""), verifiedBranch, 1693148880, sigVerifyBranch2, "verify-branch2")
	unverifiedBranch := commit(tree("", "", u, ""), verified2, 1693148942, "", "unverify branch")
	unverifiedBranch2 := commit(tree("", "", u, u), unverifiedBranch, 1693148963, "", "unverify branch2")
	// the signatures only match these exact commits
	require.Equal(t, []string{
		"9779d17a04f1e2640583d35703c62460b2d86e0a", "72920278f2f999e3005801e5d5b8ab8139d3641c",
		"e84e452c3a20c02dee17ec2f63c0cb9ef6c759eb", "d766f2917716d45be24bfa968b8409544941be32",
		"bb87653e0819460e79b5f075f2563f583cbbf18c", "93eac826f6188f34646cea81bf426aa5ba7d3bfe",
		"cba4c30c196a0e03e7bdf6eeb8393d14b9d073aa", "9ce3f779ae33f31fce17fac3c512047b75d7498b",
	}, []string{unverified, unverified2, verified, verified2, verifiedBranch, verifiedBranch2, unverifiedBranch, unverifiedBranch2})
	run(gitcmd.NewCommand("update-ref", "refs/heads/main").AddDynamicArguments(verified2), "")

	gitRepo, err := git.OpenRepositoryLocal(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { gitRepo.Close() })
	return gitRepo
}

func TestVerifyCommits(t *testing.T) {
	unittest.PrepareTestEnv(t)
	gitRepo := createVerificationRepo(t)

	objectFormat, err := gitRepo.GetObjectFormat(t.Context())
	assert.NoError(t, err)

	testCases := []struct {
		base, head string
		verified   bool
	}{
		{"72920278f2f999e3005801e5d5b8ab8139d3641c", "d766f2917716d45be24bfa968b8409544941be32", true},
		{objectFormat.EmptyObjectID().String(), "93eac826f6188f34646cea81bf426aa5ba7d3bfe", true}, // New branch with verified commit
		{"9779d17a04f1e2640583d35703c62460b2d86e0a", "72920278f2f999e3005801e5d5b8ab8139d3641c", false},
		{objectFormat.EmptyObjectID().String(), "9ce3f779ae33f31fce17fac3c512047b75d7498b", false},      // New branch with unverified commit
		{"9ce3f779ae33f31fce17fac3c512047b75d7498b", "93eac826f6188f34646cea81bf426aa5ba7d3bfe", true},  // Force push removing unverified commits
		{"93eac826f6188f34646cea81bf426aa5ba7d3bfe", "9ce3f779ae33f31fce17fac3c512047b75d7498b", false}, // Force push adding unverified commits
	}

	for _, tc := range testCases {
		err = verifyCommits(t.Context(), tc.base, tc.head, gitRepo, nil)
		if tc.verified {
			assert.NoError(t, err)
		} else {
			assert.Error(t, err)
		}
	}

	// the pushed commits are quarantined, only the hook's env makes them readable
	emptyDir := t.TempDir()
	require.NoError(t, git.InitRepositoryLocal(t.Context(), emptyDir, true, git.Sha1ObjectFormat.Name(), "main"))
	emptyRepo, err := git.OpenRepositoryLocal(t.Context(), emptyDir)
	require.NoError(t, err)
	defer emptyRepo.Close()
	env := generateGitEnv(&private.HookOptions{GitObjectDirectory: filepath.Join(gitRepo.GitRepoLocation(), "objects")})
	assert.NoError(t, verifyCommits(t.Context(), "72920278f2f999e3005801e5d5b8ab8139d3641c", "93eac826f6188f34646cea81bf426aa5ba7d3bfe", emptyRepo, env))
	err = verifyCommits(t.Context(), "72920278f2f999e3005801e5d5b8ab8139d3641c", "9ce3f779ae33f31fce17fac3c512047b75d7498b", emptyRepo, env)
	assert.ErrorContains(t, err, "Unverified commit: 9ce3f779ae33f31fce17fac3c512047b75d7498b")

	err = verifyCommits(t.Context(), objectFormat.EmptyObjectID().String(), "gitea-missing-revision", gitRepo, nil)
	assert.ErrorContains(t, err, "fatal: ambiguous argument 'gitea-missing-revision'")
}
