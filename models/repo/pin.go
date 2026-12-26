// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"cmp"
	"context"
	"slices"

	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

const maxPinnedRepos = 6

// RepositoryPin is a repository shown at the top of a user or organization profile
type RepositoryPin struct {
	ID       int64 `xorm:"pk autoincr"`
	OwnerID  int64 `xorm:"UNIQUE(s) NOT NULL"` // the owner of the profile, not of the repository
	RepoID   int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
	PinOrder int   `xorm:"NOT NULL DEFAULT 0"`
}

func init() {
	db.RegisterModel(new(RepositoryPin))
}

// loadOwnPins returns the pins of a profile in pin order, and removes those its owner can't see anymore
func loadOwnPins(ctx context.Context, owner *user_model.User) ([]*RepositoryPin, error) {
	var pins []*RepositoryPin
	if err := db.GetEngine(ctx).Where("owner_id = ?", owner.ID).OrderBy("pin_order, id").Find(&pins); err != nil {
		return nil, err
	}
	visibleRepos, err := GetPinnedRepos(ctx, owner.ID, owner)
	if err != nil {
		return nil, err
	}
	// the owner can't unpin a repository they can't see anymore, so it must not count towards the limit or the position
	visibleRepoIDs := visibleRepos.IDs()
	var stalePinIDs []int64
	pins = slices.DeleteFunc(pins, func(pin *RepositoryPin) bool {
		if slices.Contains(visibleRepoIDs, pin.RepoID) {
			return false
		}
		stalePinIDs = append(stalePinIDs, pin.ID)
		return true
	})
	return pins, db.DeleteByIDs[RepositoryPin](ctx, stalePinIDs...)
}

// PinRepo pins the repository to the profile of a user or organization, the caller must check the permissions
func PinRepo(ctx context.Context, owner *user_model.User, repoID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		pins, err := loadOwnPins(ctx, owner)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(pins, func(pin *RepositoryPin) bool { return pin.RepoID == repoID }) {
			return nil
		}
		if len(pins) >= maxPinnedRepos {
			return util.ErrorWrapTranslatable(util.NewInvalidArgumentErrorf("the maximum number of pinned repositories has been reached"), "repo.pin.limit_reached", maxPinnedRepos)
		}
		pin := &RepositoryPin{OwnerID: owner.ID, RepoID: repoID, PinOrder: 1}
		if len(pins) > 0 {
			pin.PinOrder = pins[len(pins)-1].PinOrder + 1
		}
		return db.Insert(ctx, pin)
	})
}

// MovePinnedRepo moves the repository to a position from 1 to the number of pins, the caller must check the permissions
func MovePinnedRepo(ctx context.Context, owner *user_model.User, repoID int64, position int) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		pins, err := loadOwnPins(ctx, owner)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(pins, func(pin *RepositoryPin) bool { return pin.RepoID == repoID })
		if index == -1 {
			return util.NewNotExistErrorf("the repository is not pinned")
		}
		if position < 1 || position > len(pins) {
			return util.NewInvalidArgumentErrorf("the position must be between 1 and %d", len(pins))
		}
		movedPin := pins[index]
		pins = slices.Insert(slices.Delete(pins, index, index+1), position-1, movedPin)
		for i, pin := range pins {
			pin.PinOrder = i + 1
		}
		slices.SortFunc(pins, func(a, b *RepositoryPin) int { return cmp.Compare(a.ID, b.ID) }) // a fixed update order avoids deadlocks
		for _, pin := range pins {
			if _, err := db.GetEngine(ctx).ID(pin.ID).Cols("pin_order").Update(pin); err != nil {
				return err
			}
		}
		return nil
	})
}

func UnpinRepo(ctx context.Context, ownerID, repoID int64) error {
	_, err := db.GetEngine(ctx).Where("owner_id = ? AND repo_id = ?", ownerID, repoID).Delete(new(RepositoryPin))
	return err
}

// GetRepoPinOwnerIDs returns which of the given users and organizations have pinned the repository
func GetRepoPinOwnerIDs(ctx context.Context, repoID int64, ownerIDs ...int64) (pinOwnerIDs []int64, err error) {
	return pinOwnerIDs, db.GetEngine(ctx).Table("repository_pin").Cols("owner_id").Where("repo_id = ?", repoID).In("owner_id", ownerIDs).Find(&pinOwnerIDs)
}

// GetPinnedRepos returns the repositories pinned to a profile which the viewer can see, in pin order
func GetPinnedRepos(ctx context.Context, ownerID int64, viewer *user_model.User) (RepositoryList, error) {
	var repoIDs []int64
	if err := db.GetEngine(ctx).Table("repository_pin").Cols("repo_id").Where("owner_id = ?", ownerID).OrderBy("pin_order, id").Find(&repoIDs); err != nil {
		return nil, err
	}
	if len(repoIDs) == 0 {
		return nil, nil
	}

	opts := SearchRepoOptions{Actor: viewer, Private: viewer != nil}
	repos, _, err := SearchRepositoryByCondition(ctx, opts, SearchRepositoryCondition(opts).And(builder.In("id", repoIDs)), true)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(repos, func(a, b *Repository) int {
		return slices.Index(repoIDs, a.ID) - slices.Index(repoIDs, b.ID)
	})
	return repos, nil
}
