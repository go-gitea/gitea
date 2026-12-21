// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"cmp"
	"context"
	"strings"

	"gitea.dev/modules/git/gitcmd"
)

// RunAutoMaintenance mirrors receive-pack's automatic maintenance after a push.
func RunAutoMaintenance(ctx context.Context, repo RepositoryFacade) error {
	config, _, err := gitcmd.NewCommand("config", "--type=bool-or-int", "--get-regexp", `^(receive\.autogc|(maintenance|gc)\.auto(detach)?)$`).WithRepo(repo).RunStdString(ctx)
	if err != nil && !gitcmd.IsErrorExitCode(err, 1) { // no matching settings
		return err
	}
	if cmd := autoMaintenanceCommand(DefaultFeatures(), config); cmd != nil {
		return cmd.WithRepo(repo).RunWithStderr(ctx)
	}
	return nil
}

func autoMaintenanceCommand(features *Features, config string) *gitcmd.Command {
	settings := make(map[string]string)
	for line := range strings.SplitSeq(config, "\n") {
		if key, value, ok := strings.Cut(line, " "); ok {
			settings[key] = value
		}
	}
	disabled := func(v string) bool { return v == "false" || v == "0" }
	if disabled(settings["receive.autogc"]) {
		return nil
	}
	if !features.CheckVersionAtLeast("2.45") {
		return gitcmd.NewCommand("gc", "--auto", "--quiet")
	}
	// Since Git 2.55, gc.auto also controls maintenance when maintenance.auto is unset.
	auto := settings["maintenance.auto"]
	if auto == "" && features.CheckVersionAtLeast("2.55") {
		auto = settings["gc.auto"]
		if strings.HasPrefix(auto, "-") {
			return nil
		}
	}
	if disabled(auto) {
		return nil
	}
	cmd := gitcmd.NewCommand("maintenance", "run", "--auto", "--quiet")
	if features.CheckVersionAtLeast("2.47") {
		if disabled(cmp.Or(settings["maintenance.autodetach"], settings["gc.autodetach"])) {
			cmd.AddArguments("--no-detach")
		} else {
			cmd.AddArguments("--detach")
		}
	}
	return cmd
}
