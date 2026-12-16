// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package namespace

import (
	"context"
	"fmt"
	"slices"

	"gitea.dev/modules/globallock"
)

func lockKey(ownerID int64) string {
	return fmt.Sprintf("owner_namespace_%d", ownerID)
}

// Lock serializes changes to the names of the owners' groups and repositories.
// Hold it around the outermost transaction of the change, through commit, and re-read state after taking it.
// Several owners are locked in ID order so that concurrent transfers cannot deadlock.
func Lock(ctx context.Context, ownerIDs ...int64) (globallock.ReleaseFunc, error) {
	ids := slices.Clone(ownerIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	releasers := make([]globallock.ReleaseFunc, 0, len(ids))
	release := func() {
		for _, r := range slices.Backward(releasers) {
			r()
		}
	}
	for _, id := range ids {
		r, err := globallock.Lock(ctx, lockKey(id))
		if err != nil {
			release()
			return nil, err
		}
		releasers = append(releasers, r)
	}
	return release, nil
}
