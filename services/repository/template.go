// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	notify_service "gitea.dev/services/notify"
)

// GenerateIssueLabels generates issue labels from a template repository
func GenerateIssueLabels(ctx context.Context, templateRepo, generateRepo *repo_model.Repository) error {
	templateLabels, err := issues_model.GetLabelsByRepoID(ctx, templateRepo.ID, "", db.ListOptions{})
	if err != nil {
		return err
	}
	// Prevent insert being called with an empty slice which would result in
	// err "no element on slice when insert".
	if len(templateLabels) == 0 {
		return nil
	}

	newLabels := make([]*issues_model.Label, 0, len(templateLabels))
	for _, templateLabel := range templateLabels {
		newLabels = append(newLabels, &issues_model.Label{
			RepoID:         generateRepo.ID,
			Name:           templateLabel.Name,
			Exclusive:      templateLabel.Exclusive,
			ExclusiveOrder: templateLabel.ExclusiveOrder,
			Description:    templateLabel.Description,
			Color:          templateLabel.Color,
		})
	}
	return db.Insert(ctx, newLabels)
}

func GenerateProtectedBranch(ctx context.Context, templateRepo, generateRepo *repo_model.Repository) error {
	templateBranches, err := git_model.FindRepoProtectedBranchRules(ctx, templateRepo.ID)
	if err != nil {
		return err
	}
	// Prevent insert being called with an empty slice which would result in
	// err "no element on slice when insert".
	if len(templateBranches) == 0 {
		return nil
	}

	newBranches := make([]*git_model.ProtectedBranch, 0, len(templateBranches))
	for _, templateBranch := range templateBranches {
		templateBranch.ID = 0
		templateBranch.RepoID = generateRepo.ID
		templateBranch.UpdatedUnix = 0
		templateBranch.CreatedUnix = 0
		newBranches = append(newBranches, templateBranch)
	}
	return db.Insert(ctx, newBranches)
}

// GenerateRepository generates a repository from a template
func GenerateRepository(ctx context.Context, doer, owner *user_model.User, templateRepo *repo_model.Repository, opts GenerateRepoOptions) (_ *repo_model.Repository, err error) {
	if !doer.CanCreateRepoIn(owner) {
		return nil, repo_model.ErrReachLimitOfRepo{
			Limit: owner.MaxRepoCreation,
		}
	}

	generateRepo := &repo_model.Repository{
		OwnerID:          owner.ID,
		Owner:            owner,
		OwnerName:        owner.Name,
		Name:             opts.Name,
		LowerName:        strings.ToLower(opts.Name),
		Description:      opts.Description,
		DefaultBranch:    opts.DefaultBranch,
		IsPrivate:        opts.Private,
		IsEmpty:          !opts.GitContent || templateRepo.IsEmpty,
		IsFsckEnabled:    templateRepo.IsFsckEnabled,
		TemplateID:       templateRepo.ID,
		TrustModel:       templateRepo.TrustModel,
		ObjectFormatName: templateRepo.ObjectFormatName,
		Status:           repo_model.RepositoryBeingMigrated,
	}

	if err := provisionRepository(ctx, doer, owner, generateRepo, false, nil, true, func(ctx context.Context) error {
		if err := ensureRepoStorageNotExist(ctx, generateRepo); err != nil {
			return err
		}

		// Init git bare new repository.
		if err := git.InitRepository(ctx, generateRepo, generateRepo.ObjectFormatName, ""); err != nil {
			return fmt.Errorf("git.InitRepository: %w", err)
		} else if err := git.CreateDelegateHooks(ctx, generateRepo); err != nil {
			return fmt.Errorf("createDelegateHooks: %w", err)
		}

		// Generate the repository contents according to the template
		if opts.GitContent && !templateRepo.IsEmpty {
			if err := GenerateGitContent(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.Topics {
			if err := repo_model.GenerateTopics(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.GitHooks {
			if err := GenerateGitHooks(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.Webhooks {
			if err := GenerateWebhooks(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.Avatar && len(templateRepo.Avatar) > 0 {
			if err := generateAvatar(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.IssueLabels {
			if err := GenerateIssueLabels(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}
		if opts.ProtectedBranch {
			if err := GenerateProtectedBranch(ctx, templateRepo, generateRepo); err != nil {
				return err
			}
		}

		// Update the git repository
		if err := updateGitRepoAfterCreate(ctx, generateRepo); err != nil {
			return fmt.Errorf("updateGitRepoAfterCreate: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	notify_service.CreateRepository(ctx, doer, owner, generateRepo)

	return generateRepo, nil
}
