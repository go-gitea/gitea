// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"time"

	"gitea.dev/modules/log"
)

// DefaultUILocation is the location on the UI, so that we can display the time on UI.
var DefaultUILocation = time.Local

func loadTimeFrom(rootCfg ConfigProvider) {
	var opts struct {
		// Location the UI time display i.e. Asia/Shanghai
		// Empty means server's location setting
		DefaultUILocation string `ini:"DEFAULT_UI_LOCATION"`
	}
	mustMapSetting(rootCfg, "time", &opts)
	if opts.DefaultUILocation != "" {
		var err error
		DefaultUILocation, err = time.LoadLocation(opts.DefaultUILocation)
		if err != nil {
			log.Fatal("Load time zone failed: %v", err)
		}
	}
	if DefaultUILocation == nil {
		DefaultUILocation = time.Local
	}
}
