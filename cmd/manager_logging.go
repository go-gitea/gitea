// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"

	"gitea.dev/modules/private"

	"github.com/urfave/cli/v3"
)

func newLoggingCommand() *cli.Command {
	return &cli.Command{
		Name:  "logging",
		Usage: "Adjust logging commands",
		Commands: []*cli.Command{
			{
				Name:   "pause",
				Usage:  "Pause logging (Gitea will buffer logs up to a certain point and will drop them after that point)",
				Action: runPauseLogging,
			}, {
				Name:   "resume",
				Usage:  "Resume logging",
				Action: runResumeLogging,
			}, {
				Name:   "release-and-reopen",
				Usage:  "Cause Gitea to release and re-open files used for logging",
				Action: runReleaseReopenLogging,
			}, {
				Name:  "log-sql",
				Usage: "Set LogSQL",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "off",
						Usage: "Switch off SQL logging",
					},
				},
				Action: runSetLogSQL,
			},
		},
	}
}

func runPauseLogging(ctx context.Context, c *cli.Command) error {
	setup(ctx)
	return handleCliResponseExtra(c, private.PauseLogging(ctx))
}

func runResumeLogging(ctx context.Context, c *cli.Command) error {
	setup(ctx)
	return handleCliResponseExtra(c, private.ResumeLogging(ctx))
}

func runReleaseReopenLogging(ctx context.Context, c *cli.Command) error {
	setup(ctx)
	return handleCliResponseExtra(c, private.ReleaseReopenLogging(ctx))
}

func runSetLogSQL(ctx context.Context, c *cli.Command) error {
	setup(ctx)

	extra := private.SetLogSQL(ctx, !c.Bool("off"))
	return handleCliResponseExtra(c, extra)
}
