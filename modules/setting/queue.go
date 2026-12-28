// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// QueueSettings represent the settings for a queue from the ini
type QueueSettings struct {
	Name string `ini:"-"` // not an INI option, it is the name for [queue.the-name] section

	// General queue type, currently support: level, channel, redis, dummy
	Type string

	// data-dir for storing level queues, individual queues will default to `queues/common` meaning the queue is shared.
	// Relative paths will be made absolute against "APP_DATA_PATH"
	Datadir string

	// Default queue length before a channel queue will block
	Length int // max queue length before blocking

	// Batch size to send for batched queues
	BatchLength int

	// When `TYPE` is `level`, this provides a directory for the underlying leveldb
	// or additional options of the form `leveldb://path/to/db?option=value&....`, and will override `DATADIR`.
	// When `TYPE` is `redis` and this is left empty, it falls back to the shared [redis] CONN_STR.
	ConnStr string // for leveldb or redis

	// Provides the suffix of the default redis/disk queue name - specific queues can be overridden within in their [queue.name] sections.
	QueueName string // the name suffix for storage (db key, redis key), "set" is for unique queue

	// Provides the suffix of the default redis/disk unique queue set name - specific queues can be overridden within in their [queue.name] sections.
	SetName string // the name suffix for storage (db key, redis key), "set" is for unique queue

	// Maximum number of worker go-routines for the queue. Default value is "CpuNum/2" clipped to between 1 and 10.
	MaxWorkers int `example:""`
}

func defaultQueueSettings() QueueSettings {
	return QueueSettings{
		Type:    "level",         // dummy, channel, level, redis
		Datadir: "queues/common", // relative to AppDataPath
		Length:  100000,          // queue length before a channel queue will block

		QueueName:   "_queue",
		SetName:     "_unique",
		BatchLength: 20,
		MaxWorkers:  min(max(runtime.NumCPU()/2, 1), 10),
	}
}

func GetQueueSettings(rootCfg ConfigProvider, name string) QueueSettings {
	queueSettingsDefault := defaultQueueSettings()
	cfg := queueSettingsDefault
	cfg.Name = name
	if sec, err := rootCfg.GetSection("queue"); err == nil {
		sec.MapTo(&cfg)
	}
	if sec, err := rootCfg.GetSection("queue." + name); err == nil {
		sec.MapTo(&cfg)
		cfg.ConnStr = sec.Key("CONN_STR").String() // an empty value overrides the one of [queue]
	}

	if cfg.Datadir == "" {
		cfg.Datadir = queueSettingsDefault.Datadir
	}
	if !filepath.IsAbs(cfg.Datadir) {
		cfg.Datadir = filepath.Join(AppDataPath, cfg.Datadir)
	}
	cfg.Datadir = filepath.ToSlash(cfg.Datadir)

	// redis fallback order: [queue]/[queue.name] CONN_STR (already merged above) wins,
	// then the shared [redis] conn, then the built-in localhost default for compatibility
	if cfg.Type == "redis" && cfg.ConnStr == "" {
		cfg.ConnStr = util.IfZero(Redis.ConnStr, "redis://127.0.0.1:6379/0")
	}

	if cfg.Length <= 0 {
		cfg.Length = queueSettingsDefault.Length
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = queueSettingsDefault.MaxWorkers
	}
	if cfg.BatchLength <= 0 {
		cfg.BatchLength = queueSettingsDefault.BatchLength
	}

	return cfg
}

func validateQueueSettings(rootCfg ConfigProvider) {
	// "level" has some legacy aliases, all unknown types are used as "level" too
	validTypes := []string{"", "level", "leveldb", "levelqueue", "persistable-channel", "channel", "redis", "dummy", "immediate"}
	base := rootCfg.Section("queue")
	for _, sec := range append(base.ChildSections(), base) {
		_ = GetQueueSettings(rootCfg, strings.TrimPrefix(sec.Name(), "queue."))
		if sec.HasKey("TYPE") && !slices.Contains(validTypes, sec.Key("TYPE").String()) {
			LogStartupProblem(1, log.ERROR, "Invalid config option `[%s].TYPE`: %q, using \"level\" instead", sec.Name(), sec.Key("TYPE").String())
		}
	}
}

func LoadQueueSettings() {
	loadQueueFrom(CfgProvider)
}

func loadQueueFrom(rootCfg ConfigProvider) {
	hasOld := false
	handleOldLengthConfiguration := func(rootCfg ConfigProvider, newQueueName, oldSection, oldKey string) {
		if rootCfg.Section(oldSection).HasKey(oldKey) {
			hasOld = true
			LogStartupProblem(1, log.ERROR, "Removed queue option: `[%s].%s`. Use new options in `[queue.%s]`", oldSection, oldKey, newQueueName)
		}
	}
	handleOldLengthConfiguration(rootCfg, "issue_indexer", "indexer", "ISSUE_INDEXER_QUEUE_TYPE")
	handleOldLengthConfiguration(rootCfg, "issue_indexer", "indexer", "ISSUE_INDEXER_QUEUE_BATCH_NUMBER")
	handleOldLengthConfiguration(rootCfg, "issue_indexer", "indexer", "ISSUE_INDEXER_QUEUE_DIR")
	handleOldLengthConfiguration(rootCfg, "issue_indexer", "indexer", "ISSUE_INDEXER_QUEUE_CONN_STR")
	handleOldLengthConfiguration(rootCfg, "issue_indexer", "indexer", "UPDATE_BUFFER_LEN")
	handleOldLengthConfiguration(rootCfg, "mail", "mailer", "SEND_BUFFER_LEN")
	handleOldLengthConfiguration(rootCfg, "pr_patch_checker", "repository", "PULL_REQUEST_QUEUE_LENGTH")
	handleOldLengthConfiguration(rootCfg, "mirror", "repository", "MIRROR_QUEUE_LENGTH")
	if hasOld {
		log.Fatal("Please update your app.ini to remove deprecated config options")
	}
}
