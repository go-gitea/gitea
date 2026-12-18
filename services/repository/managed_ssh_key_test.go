// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitproxy"

	"github.com/kballard/go-shellquote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestUseOwnerSSHKey(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	orgOwner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	orgMember := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	const sshAddr = "ssh://git@example.com/repo.git"
	_, err := UseOwnerSSHKey(t.Context(), orgOwner, orgOwner, sshAddr)
	assert.ErrorIs(t, err, util.ErrUnprocessableContent)
	for _, keyOwnerID := range []int64{2, 3} {
		_, err := user_model.CreateSSHKeypair(t.Context(), keyOwnerID)
		require.NoError(t, err)
	}

	useOwnerKey, err := UseOwnerSSHKey(t.Context(), orgOwner, org3, "https://example.com/repo.git")
	require.NoError(t, err)
	assert.False(t, useOwnerKey)
	for _, owner := range []*user_model.User{orgOwner, org3} {
		useOwnerKey, err = UseOwnerSSHKey(t.Context(), orgOwner, owner, sshAddr)
		require.NoError(t, err)
		assert.True(t, useOwnerKey)
	}

	_, err = UseOwnerSSHKey(t.Context(), orgMember, org3, sshAddr)
	assert.ErrorIs(t, err, util.ErrPermissionDenied)
	_, err = UseOwnerSSHKey(t.Context(), orgMember, orgOwner, sshAddr)
	assert.ErrorIs(t, err, util.ErrPermissionDenied)
	publicOnly, err := user_model.GetDoerPermissionUser(t.Context(), 2, user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, 1, "public-only,write:repository").EncodeToString())
	require.NoError(t, err)
	_, err = UseOwnerSSHKey(t.Context(), publicOnly, orgOwner, sshAddr)
	assert.ErrorIs(t, err, util.ErrPermissionDenied)
}

func TestManagedSSHEnv(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	org3Repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	const sshAddr = "git@example.com:repo.git"

	envs, cleanup, err := ManagedSSHEnv(t.Context(), org3Repo, true, "https://example.com/repo.git")
	require.NoError(t, err)
	cleanup()
	assert.Nil(t, envs)
	_, _, err = ManagedSSHEnv(t.Context(), org3Repo, false, sshAddr)
	assert.ErrorIs(t, err, util.ErrPermissionDenied)
	_, _, err = ManagedSSHEnv(t.Context(), org3Repo, true, sshAddr)
	assert.ErrorContains(t, err, "git proxy")
	t.Cleanup(func() { gitcmd.SetExtraEnvs(nil) })
	require.NoError(t, gitproxy.Run(t.Context()))
	_, _, err = ManagedSSHEnv(t.Context(), org3Repo, true, sshAddr)
	assert.ErrorIs(t, err, util.ErrNotExist)

	ownerKey, err := user_model.CreateSSHKeypair(t.Context(), org3Repo.OwnerID)
	require.NoError(t, err)
	envs, cleanup, err = ManagedSSHEnv(t.Context(), org3Repo, true, sshAddr)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	sshCommand, ok := strings.CutPrefix(envs[len(envs)-1], "GIT_SSH_COMMAND=")
	require.True(t, ok)
	args, err := shellquote.Split(sshCommand)
	require.NoError(t, err)
	require.Contains(t, args, "-i")
	keyFile := args[slices.Index(args, "-i")+1]
	knownHosts := filepath.Join(setting.Git.HomePath, ".ssh", "known_hosts")
	for _, option := range []string{"-F none", "-o BatchMode=yes", "-o IdentitiesOnly=yes", "ProxyCommand=", "-o StrictHostKeyChecking=accept-new"} {
		assert.Contains(t, sshCommand, option)
	}
	assert.Contains(t, args, `UserKnownHostsFile="`+knownHosts+`"`) // the raw command escapes Windows backslashes
	privateKey, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	signer, err := ssh.ParsePrivateKey(privateKey)
	require.NoError(t, err)
	assert.Equal(t, ownerKey.Fingerprint, ssh.FingerprintSHA256(signer.PublicKey()))
	cleanup()
	assert.NoFileExists(t, keyFile)

	defer test.MockVariableValue(&setting.Migrations.SSHHostKeyChecking, "no")()
	defer test.MockVariableValue(&setting.Migrations.SSHCommand, "/opt/ssh")()
	sshCommand = managedSSHCommand("id", knownHosts, "")
	assert.True(t, strings.HasPrefix(sshCommand, "/opt/ssh "))
	assert.Contains(t, sshCommand, `-o StrictHostKeyChecking=no -o "UserKnownHostsFile=\"`+os.DevNull+`\""`)
}
