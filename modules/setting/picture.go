// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Avatar settings

var (
	Avatar = struct {
		Storage *Storage `ini:"-"`

		MaxWidth           int   `ini:"AVATAR_MAX_WIDTH"`
		MaxHeight          int   `ini:"AVATAR_MAX_HEIGHT"`
		MaxFileSize        int64 `ini:"AVATAR_MAX_FILE_SIZE"`
		MaxOriginSize      int64 `ini:"AVATAR_MAX_ORIGIN_SIZE"`
		RenderedSizeFactor int   `ini:"AVATAR_RENDERED_SIZE_FACTOR"`
	}{
		MaxWidth:           4096,
		MaxHeight:          4096,
		MaxFileSize:        1048576,
		MaxOriginSize:      262144,
		RenderedSizeFactor: 2,
	}

	GravatarSource string

	RepoAvatar = struct {
		Storage *Storage `ini:"-"`

		Fallback      string `ini:"REPOSITORY_AVATAR_FALLBACK"`
		FallbackImage string `ini:"REPOSITORY_AVATAR_FALLBACK_IMAGE"`
	}{
		Fallback: "none",
	}
)

var defaultAvatar = Avatar

func loadAvatarsFrom(rootCfg ConfigProvider) error {
	Avatar = defaultAvatar
	mustMapSetting(rootCfg, "picture", &Avatar)
	opts := struct {
		AvatarStorageType string
		AvatarUploadPath  string
		GravatarSource    string
	}{GravatarSource: "gravatar"}
	mustMapSetting(rootCfg, "picture", &opts)

	avatarSec := rootCfg.Section("avatar")
	// Specifically default PATH to AVATAR_UPLOAD_PATH
	setKeyDefault(avatarSec, "PATH", opts.AvatarUploadPath)

	var err error
	Avatar.Storage, err = getStorage(rootCfg, "avatars", opts.AvatarStorageType, avatarSec)
	if err != nil {
		return err
	}

	switch opts.GravatarSource {
	case "gravatar":
		GravatarSource = "https://secure.gravatar.com/avatar/"
	case "libravatar":
		GravatarSource = "https://seccdn.libravatar.org/avatar/"
	default:
		GravatarSource = opts.GravatarSource
	}

	deprecatedSettingDB(rootCfg, "picture", "DISABLE_GRAVATAR")
	deprecatedSettingDB(rootCfg, "picture", "ENABLE_FEDERATED_AVATAR")

	return nil
}

var defaultRepoAvatar = RepoAvatar

func loadRepoAvatarFrom(rootCfg ConfigProvider) error {
	RepoAvatar = defaultRepoAvatar
	RepoAvatar.FallbackImage = AppSubURL + "/assets/img/repo_default.png"
	mustMapSetting(rootCfg, "picture", &RepoAvatar)
	var opts struct {
		StorageType string `ini:"REPOSITORY_AVATAR_STORAGE_TYPE"`
		UploadPath  string `ini:"REPOSITORY_AVATAR_UPLOAD_PATH"`
	}
	mustMapSetting(rootCfg, "picture", &opts)

	repoAvatarSec := rootCfg.Section("repo-avatar")
	// Specifically default PATH to REPOSITORY_AVATAR_UPLOAD_PATH
	setKeyDefault(repoAvatarSec, "PATH", opts.UploadPath)

	var err error
	RepoAvatar.Storage, err = getStorage(rootCfg, "repo-avatars", opts.StorageType, repoAvatarSec)
	if err != nil {
		return err
	}

	return nil
}
