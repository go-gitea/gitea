// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type AttachmentSettingType struct {
	Storage      *Storage `ini:"-"`
	Enabled      bool
	AllowedTypes string
	MaxSize      int64
	MaxFiles     int
}

var Attachment AttachmentSettingType

func loadAttachmentFrom(rootCfg ConfigProvider) (err error) {
	Attachment = withDefaults(AttachmentSettingType{}, "attachment")
	mustMapSetting(rootCfg, "attachment", &Attachment)
	sec, _ := rootCfg.GetSection("attachment")
	Attachment.Storage, err = getStorage(rootCfg, "attachments", "", sec)
	return err
}
