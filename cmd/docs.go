// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"fmt"
	"os"

	cli_docs "github.com/urfave/cli-docs/v3"
	"github.com/urfave/cli/v3"
)

func newDocsCommand() *cli.Command {
	return &cli.Command{
		Name:        "docs",
		Usage:       "Output CLI documentation",
		Description: "A command to output Gitea's CLI documentation, optionally to a file.",
		Action:      runDocs,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "man",
				Usage: "Output man pages instead",
			},
			&cli.StringFlag{
				Name:    "output",
				Aliases: []string{"o"},
				Usage:   "Path to output to instead of stdout (will overwrite if exists)",
			},
		},
	}
}

func runDocs(_ context.Context, cmd *cli.Command) error {
	docs, err := cli_docs.ToMarkdown(cmd.Root())
	if cmd.Bool("man") {
		docs, err = cli_docs.ToMan(cmd.Root())
	}
	if err != nil {
		return err
	}

	out := os.Stdout
	if cmd.String("output") != "" {
		fi, err := os.Create(cmd.String("output"))
		if err != nil {
			return err
		}
		defer fi.Close()
		out = fi
	}

	_, err = fmt.Fprintln(out, docs)
	return err
}
