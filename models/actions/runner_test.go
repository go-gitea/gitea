// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"
	"time"

	"gitea.dev/modules/container"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
)

func TestShouldPersistRunnerTimestamps(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		persist  func(timeutil.TimeStamp, time.Time) bool
		interval time.Duration
		freshAge time.Duration
	}{
		{"online", ShouldPersistLastOnline, RunnerHeartbeatInterval, 5 * time.Second},
		{"active", ShouldPersistLastActive, RunnerActiveInterval, time.Second},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			now := time.Now()
			for _, tt := range []struct {
				name string
				last timeutil.TimeStamp
				want bool
			}{
				{"fresh, skip write", timeutil.TimeStamp(now.Add(-scenario.freshAge).Unix()), false},
				{"exactly at interval, write", timeutil.TimeStamp(now.Add(-scenario.interval).Unix()), true},
				{"stale, write", timeutil.TimeStamp(now.Add(-2 * scenario.interval).Unix()), true},
				{"zero (never seen), write", 0, true},
			} {
				t.Run(tt.name, func(t *testing.T) {
					assert.Equal(t, tt.want, scenario.persist(tt.last, now))
				})
			}
		})
	}
}

func TestCanRunJob(t *testing.T) {
	runner := &ActionRunner{AgentLabels: []string{"self-hosted", "Linux", "X64"}, Group: &ActionRunnerGroup{LowerName: "gpu"}}
	assert.True(t, runner.CanRunJob("gpu", []string{"SELF-HOSTED", "linux"}, nil))
	assert.False(t, runner.CanRunJob("gpu", []string{"linux", "arm64"}, nil))
	assert.True(t, runner.CanRunJob("gpu", nil, nil))
	assert.False(t, runner.CanRunJob("", nil, nil))
	assert.False(t, runner.CanRunJob("cpu", []string{"linux"}, nil))
	assert.False(t, (&ActionRunner{AgentLabels: []string{"gpu"}}).CanRunJob("gpu", nil, nil))
	assert.True(t, runner.CanRunJob("ent/gpu", nil, nil))
	assert.True(t, runner.CanRunJob("enterprise/gpu", nil, nil))
	assert.False(t, runner.CanRunJob("org/gpu", nil, nil))
	ownerRunner := &ActionRunner{Group: &ActionRunnerGroup{OwnerID: 3, LowerName: "gpu"}}
	assert.True(t, ownerRunner.CanRunJob("org/gpu", nil, nil))
	assert.True(t, ownerRunner.CanRunJob("organization/gpu", nil, nil))
	assert.False(t, ownerRunner.CanRunJob("ent/gpu", nil, nil))
	assert.False(t, (&ActionRunner{Group: &ActionRunnerGroup{LowerName: "s"}}).CanRunJob("ſ", nil, nil))

	ownerGroupNames := container.SetOf("gpu")
	assert.False(t, runner.CanRunJob("gpu", nil, ownerGroupNames), "the owner's group takes precedence for a bare name")
	assert.True(t, runner.CanRunJob("ent/gpu", nil, ownerGroupNames))
	assert.True(t, ownerRunner.CanRunJob("gpu", nil, ownerGroupNames))
	assert.False(t, ownerRunner.CanRunJob("gpu", nil, nil))
}

func TestSortRunnersByVersion(t *testing.T) {
	versions := []string{"v0.2.11", "dev", "v0.2.9", "v1.0.0", "v1.0.0-rc1", "", "0.2.9"}
	runners := make([]*ActionRunner, len(versions))
	for i, v := range versions {
		runners[i] = &ActionRunner{ID: int64(i), Version: v}
	}
	sorted := func(desc bool) (out []string) {
		sortRunnersByVersion(runners, desc)
		for _, r := range runners {
			out = append(out, r.Version)
		}
		return out
	}
	assert.Equal(t, []string{"", "dev", "v0.2.9", "0.2.9", "v0.2.11", "v1.0.0-rc1", "v1.0.0"}, sorted(false))
	assert.Equal(t, []string{"v1.0.0", "v1.0.0-rc1", "v0.2.11", "v0.2.9", "0.2.9", "dev", ""}, sorted(true))
}
