// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import "strconv"

// DEPRECATED should not be removed because users maybe upgrade from lower version to the latest version
// if these are removed, the warning will not be shown
// - will need to set default for [queue.task] LENGTH to 1000 though
func loadTaskFrom(rootCfg ConfigProvider) {
	taskSec := rootCfg.Section("task")
	queueTaskSec := rootCfg.Section("queue.task")

	deprecatedSetting(rootCfg, "task", "QUEUE_TYPE", "queue.task", "TYPE")
	deprecatedSetting(rootCfg, "task", "QUEUE_CONN_STR", "queue.task", "CONN_STR")
	deprecatedSetting(rootCfg, "task", "QUEUE_LENGTH", "queue.task", "LENGTH")

	switch taskSec.Key("QUEUE_TYPE").MustString("channel") {
	case "channel":
		setKeyDefault(queueTaskSec, "TYPE", "persistable-channel")
		setKeyDefault(queueTaskSec, "CONN_STR", taskSec.Key("QUEUE_CONN_STR").String())
	case "redis":
		setKeyDefault(queueTaskSec, "TYPE", "redis")
		setKeyDefault(queueTaskSec, "CONN_STR", taskSec.Key("QUEUE_CONN_STR").MustString("addrs=127.0.0.1:6379 db=0"))
	}
	length := queueTaskSec.Key("LENGTH").MustInt(taskSec.Key("QUEUE_LENGTH").MustInt(1000))
	queueTaskSec.Key("LENGTH").SetValue(strconv.Itoa(length))
}
