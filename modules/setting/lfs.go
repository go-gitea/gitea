// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import "time"

// LFS represents the server-side configuration for Git LFS.
// Ideally these options should be in a section like "[lfs_server]",
// but they are in "[server]" section due to historical reasons.
// Could be refactored in the future while keeping backwards compatibility.
var LFS = struct {
	// Enables git-lfs support. true or false, default is false.
	StartServer bool `ini:"LFS_START_SERVER"`

	// Enables git-lfs SSH protocol support. true or false, default is false.
	AllowPureSSH   bool   `ini:"LFS_ALLOW_PURE_SSH"`
	JWTSecretBytes []byte `ini:"-"`

	// LFS authentication validity period (in time.Duration), pushes taking longer than this may fail.
	HTTPAuthExpiry time.Duration `ini:"LFS_HTTP_AUTH_EXPIRY" zero:"allowed"`

	// Maximum allowed LFS file size in bytes (Set to 0 for no limit).
	MaxFileSize int64 `ini:"LFS_MAX_FILE_SIZE"`

	// Maximum number of locks returned per page
	LocksPagingNum int `ini:"LFS_LOCKS_PAGING_NUM"`

	// When clients make lfs batch requests, reject them if there are more pointers than this number
	// zero means 'unlimited'
	MaxBatchSize int      `ini:"LFS_MAX_BATCH_SIZE"`
	Storage      *Storage `ini:"-"`
}{
	HTTPAuthExpiry: 24 * time.Hour,
	LocksPagingNum: 50,
}

// LFSClient represents configuration for Gitea's LFS clients, for example: mirroring upstream Git LFS
var LFSClient = struct {
	// Limit the number of pointers in each batch request to this number
	BatchSize int `ini:"BATCH_SIZE"`

	// Limit the number of concurrent upload/download operations within a batch
	BatchOperationConcurrency int `ini:"BATCH_OPERATION_CONCURRENCY"`
}{
	BatchSize:                 20,
	BatchOperationConcurrency: 8, // match the default git-lfs's `lfs.concurrenttransfers` https://github.com/git-lfs/git-lfs/blob/main/docs/man/git-lfs-config.adoc#upload-and-download-transfer-settings
}

var defaultLFS = LFS

var defaultLFSClient = LFSClient

func loadLFSFrom(rootCfg ConfigProvider) error {
	LFSClient = defaultLFSClient
	LFS = defaultLFS
	mustMapSetting(rootCfg, "lfs_client", &LFSClient)

	mustMapSetting(rootCfg, "server", &LFS)
	declareOptionsOf(rootCfg.Section("server"), &struct {
		// LFS authentication secret, change this yourself
		LFSJWTSecret string `ini:"LFS_JWT_SECRET"`

		// Alternative location to specify LFS authentication secret. You cannot specify both this and LFS_JWT_SECRET, and must pick one
		LFSJWTSecretURI string `ini:"LFS_JWT_SECRET_URI" example:"file:/etc/gitea/lfs_jwt_secret"`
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
