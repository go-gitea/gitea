// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func Test_LFSClientServerConfigs(t *testing.T) {
	defer test.MockVariableValue(&LFS)()
	defer test.MockVariableValue(&LFSClient)()

	iniStr := `
[server]
LFS_MAX_BATCH_SIZE = 100
LFS_LOCKS_PAGING_NUM = -1
[lfs_client]
# will default to 20
BATCH_SIZE = 0
`
	cfg, err := NewConfigProviderFromData(iniStr)
	assert.NoError(t, err)

	assert.NoError(t, loadLFSFrom(cfg))
	assert.Equal(t, 100, LFS.MaxBatchSize)
	assert.Equal(t, 50, LFS.LocksPagingNum)
	assert.Equal(t, 20, LFSClient.BatchSize)
	assert.Equal(t, 8, LFSClient.BatchOperationConcurrency)

	iniStr = `
[lfs_client]
BATCH_SIZE = 50
BATCH_OPERATION_CONCURRENCY = 10
`
	cfg, err = NewConfigProviderFromData(iniStr)
	assert.NoError(t, err)

	assert.NoError(t, loadLFSFrom(cfg))
	assert.Equal(t, 50, LFSClient.BatchSize)
	assert.Equal(t, 10, LFSClient.BatchOperationConcurrency)
}
