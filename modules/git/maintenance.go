// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"strings"

	"gitea.dev/modules/git/gitcmd"
)

// RunAutoMaintenance runs the automatic maintenance that receive-pack runs after a push, unless "receive.autogc" is false.
// The maintenance detaches itself, so it does not delay the caller.
func RunAutoMaintenance(ctx context.Context, repo RepositoryFacade) error {
	autoGC, _, err := gitcmd.NewCommand("config", "--type=bool", "--default=true", "receive.autogc").WithRepo(repo).RunStdString(ctx)
	if err != nil {
		return err
	} else if strings.TrimSpace(autoGC) != "true" {
		return nil
	}
	cmd := gitcmd.NewCommand("gc", "--auto", "--quiet") // what receive-pack runs before git 2.47
	if DefaultFeatures().CheckVersionAtLeast("2.47") {
		cmd = gitcmd.NewCommand("maintenance", "run", "--auto", "--quiet", "--detach")
	}
	return cmd.WithRepo(repo).RunWithStderr(ctx)
}
