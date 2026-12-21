// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"gitea.dev/modules/git/gitcmd"

	"github.com/hashicorp/go-version"
	"github.com/stretchr/testify/assert"
)

func TestAutoMaintenanceCommand(t *testing.T) {
	const maintenance = "maintenance run --auto --quiet"
	for _, tc := range []struct{ gitVersion, config, want string }{
		{"2.44", "", "gc --auto --quiet"},
		{"2.45", "", maintenance},
		{"2.46", "maintenance.auto false", ""},
		{"2.47", "", maintenance + " --detach"},
		{"2.47", "receive.autogc 0", ""},
		{"2.47", "gc.autodetach false", maintenance + " --no-detach"},
		{"2.47", "maintenance.autodetach false\ngc.autodetach true", maintenance + " --no-detach"},
		{"2.54", "gc.auto 0", maintenance + " --detach"},
		{"2.55", "gc.auto 0", ""},
		{"2.55", "gc.auto 0\nmaintenance.auto true", maintenance + " --detach"},
	} {
		features := &Features{gitVersion: version.Must(version.NewVersion(tc.gitVersion))}
		cmd := autoMaintenanceCommand(features, tc.config)
		if tc.want == "" {
			assert.Nil(t, cmd, tc.config)
		} else if assert.NotNil(t, cmd, tc.config) {
			assert.Equal(t, gitcmd.NewCommand().LogString()+" "+tc.want, cmd.LogString(), tc.config)
		}
	}
}

func TestParseGitVersion(t *testing.T) {
	v, err := parseGitVersionLine("git version 2.29.3")
	assert.NoError(t, err)
	assert.Equal(t, "2.29.3", v.String())

	v, err = parseGitVersionLine("git version 2.29.3.windows.1")
	assert.NoError(t, err)
	assert.Equal(t, "2.29.3", v.String())

	v, err = parseGitVersionLine("git version 2.28.0.618.gf4bc123cb7")
	assert.NoError(t, err)
	assert.Equal(t, "2.28.0", v.String())

	_, err = parseGitVersionLine("git version")
	assert.Error(t, err)

	_, err = parseGitVersionLine("git version windows")
	assert.Error(t, err)
}

func TestCheckGitVersionCompatibility(t *testing.T) {
	assert.NoError(t, checkGitVersionCompatibility(version.Must(version.NewVersion("2.43.0"))))
	assert.ErrorContains(t, checkGitVersionCompatibility(version.Must(version.NewVersion("2.43.1"))), "regression bug of GIT_FLUSH")
	assert.NoError(t, checkGitVersionCompatibility(version.Must(version.NewVersion("2.43.2"))))
}
