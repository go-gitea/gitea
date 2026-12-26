// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package updatechecker

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"gitea.dev/modules/jsonlimit"
	"gitea.dev/modules/proxy"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/system"

	"github.com/hashicorp/go-version"
)

// CheckerState stores the remote version from the JSON endpoint
type CheckerState struct {
	LatestVersion string
}

func (CheckerState) StateName() string {
	return "update-checker"
}

// EmailNotificationState stores the last version for which an email notification was sent
type EmailNotificationState struct {
	LastEmailedVersion string
}

func (EmailNotificationState) StateName() string {
	return "update-checker-email"
}

// GiteaUpdateChecker returns error when new version of Gitea is available
func GiteaUpdateChecker(httpEndpoint string) error {
	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy: proxy.Proxy(),
		},
	}

	req, err := http.NewRequest(http.MethodGet, httpEndpoint, nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	type respType struct {
		Latest struct {
			Version string `json:"version"`
		} `json:"latest"`
	}
	respData := respType{}
	err = jsonlimit.DecodeWithLimit(resp.Body, 100*1024, &respData)
	if err != nil {
		return err
	}

	return UpdateRemoteVersion(req.Context(), respData.Latest.Version)
}

// UpdateRemoteVersion updates the latest available version of Gitea
func UpdateRemoteVersion(ctx context.Context, version string) (err error) {
	return system.AppState.Set(ctx, &CheckerState{LatestVersion: version})
}

// GetRemoteVersion returns the current remote version (or currently installed version if fail to fetch from DB)
func GetRemoteVersion(ctx context.Context) string {
	item := new(CheckerState)
	if err := system.AppState.Get(ctx, item); err != nil {
		return ""
	}
	return item.LatestVersion
}

// GetNeedUpdate returns true whether a newer version of Gitea is available
func GetNeedUpdate(ctx context.Context) bool {
	curVer, err := version.NewVersion(setting.AppVer)
	if err != nil {
		// return false to fail silently
		return false
	}
	remoteVerStr := GetRemoteVersion(ctx)
	if remoteVerStr == "" {
		// no remote version is known
		return false
	}
	remoteVer, err := version.NewVersion(remoteVerStr)
	if err != nil {
		// return false to fail silently
		return false
	}
	return curVer.LessThan(remoteVer)
}

// UpdateLastEmailedVersion updates the last version for which an email notification was sent
func UpdateLastEmailedVersion(ctx context.Context, version string) error {
	return system.AppState.Set(ctx, &EmailNotificationState{LastEmailedVersion: version})
}

// GetLastEmailedVersion returns the last version for which an email notification was sent, it is empty if there is none
func GetLastEmailedVersion(ctx context.Context) (string, error) {
	state := new(EmailNotificationState)
	if err := system.AppState.Get(ctx, state); err != nil {
		return "", err
	}
	return state.LastEmailedVersion, nil
}

// announceableVersionPattern matches the versions which are announced by email: a release or a release candidate.
// The version comes from a remote endpoint and ends up in emails, so nothing else is accepted.
var announceableVersionPattern = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}(-rc[0-9]{1,3})?$`)

// GetNeedEmailNotification returns whether a newer version is available that has not been emailed about yet,
// together with the current and the new version.
func GetNeedEmailNotification(ctx context.Context) (need bool, currentVersion, newVersion string) {
	if !GetNeedUpdate(ctx) {
		return false, "", ""
	}
	remoteVersion := strings.TrimPrefix(GetRemoteVersion(ctx), "v")
	if !announceableVersionPattern.MatchString(remoteVersion) {
		return false, "", ""
	}
	lastEmailedVersion, err := GetLastEmailedVersion(ctx)
	if err != nil {
		// do not risk sending the same email on every run while the state can't be read
		return false, "", ""
	}
	if lastEmailedVersion != "" {
		remoteVer, errRemote := version.NewVersion(remoteVersion)
		lastVer, errLast := version.NewVersion(lastEmailedVersion)
		// only a version newer than the announced one is announced, so an endpoint going back and forth can't cause repeats
		if errRemote != nil || (errLast == nil && !lastVer.LessThan(remoteVer)) {
			return false, "", ""
		}
	}
	return true, setting.AppVer, remoteVersion
}
