// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type AttachmentSettingType struct {
	Storage      *Storage `ini:"-"`
	AllowedTypes string
	MaxSize      int64
	MaxFiles     int
	Enabled      bool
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
