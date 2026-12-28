// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Avatar settings

var (
	Avatar = struct {
		Storage *Storage `ini:"-"`

		// Max Width and Height of uploaded avatars.
		// This is to limit the amount of RAM used when resizing the image.
		MaxWidth  int `ini:"AVATAR_MAX_WIDTH"`
		MaxHeight int `ini:"AVATAR_MAX_HEIGHT"`

		// The multiplication factor for rendered avatar images.
		// Larger values result in finer rendering on HiDPI devices.
		RenderedSizeFactor int `ini:"AVATAR_RENDERED_SIZE_FACTOR"`

		// Maximum allowed file size for uploaded avatars.
		// This is to limit the amount of RAM used when resizing the image.
		MaxFileSize int64 `ini:"AVATAR_MAX_FILE_SIZE"`

		// If the uploaded file is not larger than this byte size, the image will be used as is, without resizing/converting.
		MaxOriginSize int64 `ini:"AVATAR_MAX_ORIGIN_SIZE"`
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

		// How Gitea deals with missing repository avatars
		// none = no avatar will be displayed; random = random avatar will be displayed; image = default image will be used
		Fallback string `ini:"REPOSITORY_AVATAR_FALLBACK" enum:"none,random,image"`

		// Image URL for the "image" fallback, used as-is, defaults to Gitea's builtin repository avatar
		FallbackImage string `ini:"REPOSITORY_AVATAR_FALLBACK_IMAGE" example:""`
	}{
		Fallback: "none",
	}
)

var defaultAvatar = Avatar

func loadAvatarsFrom(rootCfg ConfigProvider) error {
	Avatar = defaultAvatar
	mustMapSetting(rootCfg, "picture", &Avatar)
	opts := struct {
		AvatarUploadPath string `example:"avatars"`

		// "gravatar", "libravatar", or any other Gravatar-compatible source, like: https://cn.gravatar.com/avatar/
		GravatarSource string
	}{GravatarSource: "gravatar"}
	mustMapSetting(rootCfg, "picture", &opts)

	avatarSec := rootCfg.Section("avatar")
	// Specifically default PATH to AVATAR_UPLOAD_PATH
	setKeyDefault(avatarSec, "PATH", opts.AvatarUploadPath)

	var err error
	Avatar.Storage, err = getStorage(rootCfg, "avatars", rootCfg.Section("picture").Key("AVATAR_STORAGE_TYPE").String(), avatarSec)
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

	declareOptionsOf(rootCfg.Section("picture"), &struct {
		// Deprecated, see Web UI Admin Panel -> Config -> Settings
		DisableGravatar bool `ini:"DISABLE_GRAVATAR"`

		// Federated avatar lookup uses DNS to discover avatar associated
		// with emails, see https://www.libravatar.org
		// Deprecated, see Web UI Admin Panel -> Config -> Settings
		EnableFederatedAvatar bool `ini:"ENABLE_FEDERATED_AVATAR"`
	}{DisableGravatar: true}) // read by PictureStruct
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
		UploadPath string `ini:"REPOSITORY_AVATAR_UPLOAD_PATH" example:"repo-avatars"`
	}
	mustMapSetting(rootCfg, "picture", &opts)

	repoAvatarSec := rootCfg.Section("repo-avatar")
	// Specifically default PATH to REPOSITORY_AVATAR_UPLOAD_PATH
	setKeyDefault(repoAvatarSec, "PATH", opts.UploadPath)

	var err error
	RepoAvatar.Storage, err = getStorage(rootCfg, "repo-avatars", rootCfg.Section("picture").Key("REPOSITORY_AVATAR_STORAGE_TYPE").String(), repoAvatarSec)
	return err
}
