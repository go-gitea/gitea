// Copyright 2016 The Gogs Authors. All rights reserved.
// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/services/audit"

	"github.com/urfave/cli/v3"
)

func newAdminCommand() *cli.Command {
	return &cli.Command{
		Name:  "admin",
		Usage: "Perform common administrative operations",
		Commands: []*cli.Command{
			newUserCommand(),
			newRepoSyncReleasesCommand(),
			newRegenerateCommand(),
			newAuthCommand(),
			newSendMailCommand(),
		},
	}
}

func newRepoSyncReleasesCommand() *cli.Command {
	return &cli.Command{
		Name:   "repo-sync-releases",
		Usage:  "Synchronize repository releases with tags",
		Action: runRepoSyncReleases,
	}
}

func newRegenerateCommand() *cli.Command {
	return &cli.Command{
		Name:  "regenerate",
		Usage: "Regenerate specific files",
		Commands: []*cli.Command{
			newRegenerateHooksCommand(),
			newRegenerateKeysCommand(),
		},
	}
}

func newAuthCommand() *cli.Command {
	return &cli.Command{
		Name:  "auth",
		Usage: "Modify external auth providers",
		Before: func(ctx context.Context, _ *cli.Command) (context.Context, error) {
			return audit.WithCLIDoer(ctx), nil
		},
		Commands: []*cli.Command{
			microcmdAuthAddOauth(),
			microcmdAuthUpdateOauth(),
			microcmdAuthAddLdapBindDn(),
			microcmdAuthUpdateLdapBindDn(),
			microcmdAuthAddLdapSimpleAuth(),
			microcmdAuthUpdateLdapSimpleAuth(),
			microcmdAuthAddSMTP(),
			microcmdAuthUpdateSMTP(),
			newAuthListCommand(),
			newAuthDeleteCommand(),
		},
	}
}

func newSendMailCommand() *cli.Command {
	return &cli.Command{
		Name:   "sendmail",
		Usage:  "Send a message to all users",
		Action: runSendMail,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "title",
				Usage:    "a title of a message",
				Required: true,
			},
			&cli.StringFlag{
				Name:  "content",
				Usage: "a content of a message",
				Value: "",
			},
			&cli.BoolFlag{
				Name:    "force",
				Aliases: []string{"f"},
				Usage:   "A flag to bypass a confirmation step",
			},
		},
	}
}

func idFlag() *cli.Int64Flag {
	return &cli.Int64Flag{
		Name:  "id",
		Usage: "ID of authentication source",
	}
}

func runRepoSyncReleases(ctx context.Context, _ *cli.Command) error {
	if err := initDB(ctx); err != nil {
		return err
	}

	if err := git.InitSimple(); err != nil {
		return err
	}

	log.Trace("Synchronizing repository releases (this may take a while)")
	return db.Iterate(ctx, nil, func(ctx context.Context, repo *repo_model.Repository) error {
		log.Trace("Synchronizing repo %s", repo.FullName())
		gitRepo, err := git.OpenRepository(ctx, repo)
		if err != nil {
			log.Warn("OpenRepository: %v", err)
			return nil
		}
		defer gitRepo.Close()

		if _, err = repo_module.SyncReleasesWithTags(ctx, repo, gitRepo); err != nil {
			log.Warn(" SyncReleasesWithTags: %v", err)
		}
		return nil
	})
}
