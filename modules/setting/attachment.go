// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type AttachmentSettingType struct {
	Storage *Storage `ini:"-"`

	// Whether issue, pull-request and release attachments are enabled. Defaults to `true`
	// ALLOWED_TYPES/MAX_SIZE/MAX_FILES in this section only affect issue and pull-request attachments, not release attachments.
	// Release attachment has its own config options in [repository.release] section.
	Enabled bool

	// Comma-separated list of allowed issue/pull-request attachment file extensions (`.zip`), mime types (`text/plain`) or wildcard type (`image/*`, `audio/*`, `video/*`). `*/*` allows all types, an empty value uses the default list.
	AllowedTypes string

	// Max size of each issue/pull-request attachment file. Defaults to 100MB
	MaxSize int64

	// Max number of issue/pull-request attachment files per upload. Defaults to 5
	MaxFiles int
}

var Attachment AttachmentSettingType

func loadAttachmentFrom(rootCfg ConfigProvider) (err error) {
	Attachment = AttachmentSettingType{
		AllowedTypes: ".avif,.cpuprofile,.csv,.dmp,.docx,.fodg,.fodp,.fods,.fodt,.gif,.gz,.jpeg,.jpg,.json,.jsonc,.jxl,.log,.md,.mov,.mp4,.odf,.odg,.odp,.ods,.odt,.patch,.pdf,.png,.pptx,.svg,.tgz,.txt,.webm,.webp,.xls,.xlsx,.zip",
		MaxSize:      100,
		MaxFiles:     5,
		Enabled:      true,
	}
	mustMapSetting(rootCfg, "attachment", &Attachment)
	sec, _ := rootCfg.GetSection("attachment")
	Attachment.Storage, err = getStorage(rootCfg, "attachments", "", sec)
	return err
}
