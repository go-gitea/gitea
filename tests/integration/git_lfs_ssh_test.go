// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/web"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitLFSSSH(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		localRepoForUpload := filepath.Join(t.TempDir(), "test-upload")
		localRepoForDownload := filepath.Join(t.TempDir(), "test-download")
		apiTestContext := NewAPITestContext(t, "user2", "repo1", auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)

		var mu sync.Mutex
		var routerCalls []string
		web.RouteMock(common.RouterMockPointCommonLFS, func(ctx *context.Base) {
			mu.Lock()
			routerCalls = append(routerCalls, ctx.Req.Method+" "+ctx.Req.URL.Path)
			mu.Unlock()
		})

		withKeyFile(t, "my-testing-key", func(keyFile string) {
			t.Run("CreateUserKey", doAPICreateUserKey(apiTestContext, "test-key", keyFile))
			cloneURL := createSSHUrl(apiTestContext.GitPath(), u)
			t.Run("CloneOrigin", doGitClone(localRepoForUpload, cloneURL))

			cfg, err := setting.NewConfigProviderFromFile(setting.CustomConf)
			require.NoError(t, err)
			cfg.Section("server").Key("LFS_ALLOW_PURE_SSH").SetValue("true")
			defer test.MockVariableValue(&setting.LFS.AllowPureSSH, true)()
			require.NoError(t, cfg.Save())

			_, _, cmdErr := gitcmd.NewCommand("config", "lfs.sshtransfer", "always").
				WithDir(localRepoForUpload).
				RunStdString(t.Context())
			assert.NoError(t, cmdErr)
			pushedFiles := lfsCommitAndPushTest(t, localRepoForUpload, 10)

			t.Run("CloneLFS", doGitClone(localRepoForDownload, cloneURL))
			content, err := os.ReadFile(filepath.Join(localRepoForDownload, pushedFiles[0]))
			assert.NoError(t, err)
			assert.Len(t, content, 10)

			defer test.MockVariableValue(&setting.LFS.MaxFileSize, 10)()
			_, err = generateCommitWithNewData(t.Context(), 20, localRepoForUpload, "user2@example.com", "User Two", "lfs-data-file-")
			require.NoError(t, err)
			_, stderr, cmdErr := gitcmd.NewCommand("push", "origin", "master").WithDir(localRepoForUpload).RunStdString(t.Context())
			assert.Error(t, cmdErr)
			assert.Contains(t, stderr, "Size must be less than or equal to 10")
		})

		countBatch := slices.ContainsFunc(routerCalls, func(s string) bool {
			return strings.Contains(s, "POST /api/internal/repo/user2/repo1.git/info/lfs/objects/batch")
		})
		countUpload := slices.ContainsFunc(routerCalls, func(s string) bool {
			return strings.Contains(s, "PUT /api/internal/repo/user2/repo1.git/info/lfs/objects/")
		})
		countDownload := slices.ContainsFunc(routerCalls, func(s string) bool {
			return strings.Contains(s, "GET /api/internal/repo/user2/repo1.git/info/lfs/objects/")
		})
		nonAPIRequests := slices.ContainsFunc(routerCalls, func(s string) bool {
			fields := strings.Fields(s)
			return !strings.HasPrefix(fields[1], "/api/")
		})
		assert.NotZero(t, countBatch)
		assert.NotZero(t, countUpload)
		assert.NotZero(t, countDownload)
		assert.Zero(t, nonAPIRequests)
	})
}
