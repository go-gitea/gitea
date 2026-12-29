// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import "time"

// LFS represents the server-side configuration for Git LFS.
// Ideally these options should be in a section like "[lfs_server]",
// but they are in "[server]" section due to historical reasons.
// Could be refactored in the future while keeping backwards compatibility.
var LFS = withDefaults(struct {
	StartServer    bool          `ini:"LFS_START_SERVER"`
	AllowPureSSH   bool          `ini:"LFS_ALLOW_PURE_SSH"`
	JWTSecretBytes []byte        `ini:"-"`
	HTTPAuthExpiry time.Duration `ini:"LFS_HTTP_AUTH_EXPIRY" zero:"allowed"`
	MaxFileSize    int64         `ini:"LFS_MAX_FILE_SIZE"`
	LocksPagingNum int           `ini:"LFS_LOCKS_PAGING_NUM"`
	MaxBatchSize   int           `ini:"LFS_MAX_BATCH_SIZE"`
	Storage        *Storage      `ini:"-"`
}{}, "server")

// LFSClient represents configuration for Gitea's LFS clients, for example: mirroring upstream Git LFS
var LFSClient = withDefaults(struct {
	BatchSize                 int `ini:"BATCH_SIZE"`
	BatchOperationConcurrency int `ini:"BATCH_OPERATION_CONCURRENCY"`
}{}, "lfs_client")

var defaultLFS = LFS

var defaultLFSClient = LFSClient

func loadLFSFrom(rootCfg ConfigProvider) error {
	LFSClient = defaultLFSClient
	LFS = defaultLFS
	mustMapSetting(rootCfg, "lfs_client", &LFSClient)

	mustMapSetting(rootCfg, "server", &LFS)
	declareOptionsOf(rootCfg.Section("server"), &struct {
		LFSJWTSecret string `ini:"LFS_JWT_SECRET"`

		// Alternative location to specify LFS authentication secret. You cannot specify both this and LFS_JWT_SECRET, and must pick one
		LFSJWTSecretURI string `ini:"LFS_JWT_SECRET_URI"`
	}{})

	lfsSec, _ := rootCfg.GetSection("lfs")

	var err error
	LFS.Storage, err = getStorage(rootCfg, "lfs", "", lfsSec)
	if err != nil {
		return err
	}

	// Rest of LFS service settings
	if LFS.LocksPagingNum < 1 {
		LFS.LocksPagingNum = defaultLFS.LocksPagingNum
	}

	if LFSClient.BatchSize < 1 {
		LFSClient.BatchSize = defaultLFSClient.BatchSize
	}

	if LFSClient.BatchOperationConcurrency < 1 {
		LFSClient.BatchOperationConcurrency = defaultLFSClient.BatchOperationConcurrency
	}

	return nil
}
