// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/modules/util"
)

// FinalizeRun permanently prevents reruns of the observed attempt without deleting its logs or artifacts.
func FinalizeRun(ctx context.Context, run *actions_model.ActionRun, expectedAttemptID int64) error {
	if run.LatestAttemptID != expectedAttemptID {
		return util.NewAlreadyExistErrorf("workflow run attempt changed; reload and try again")
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		if err := actions_model.ClaimCompletedRun(ctx, run); err != nil {
			return err
		}
		run.IsFinalized = true
		return actions_model.UpdateRun(ctx, run, "is_finalized")
	})
}
