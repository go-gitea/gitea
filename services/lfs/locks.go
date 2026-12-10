// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"cmp"
	"errors"
	"net/http"
	"strconv"

	auth_model "gitea.dev/models/auth"
	git_model "gitea.dev/models/git"
	perm_model "gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	lfs_module "gitea.dev/modules/lfs"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
)

// listLocks caps even a missing or invalid limit so a request cannot load every lock.
func listLocks(ctx *context.Context, repoID int64, cursor, limit int) (locks git_model.LFSLockList, next string, ok bool) {
	if setting.LFS.LocksPagingNum > 0 && (limit <= 0 || limit > setting.LFS.LocksPagingNum) {
		limit = setting.LFS.LocksPagingNum
	}
	cursor = max(cursor, 1)
	locks, err := git_model.GetLFSLockByRepoID(ctx, repoID, cursor, limit)
	if err != nil {
		log.Error("Unable to list locks for repository ID[%d]: Error: %v", repoID, err)
		ctx.JSON(http.StatusInternalServerError, api.LFSLockError{Message: "unable to list locks : Internal Server Error"})
		return nil, "", false
	}
	if limit > 0 && len(locks) == limit {
		next = strconv.Itoa(cursor + 1)
	}
	return locks, next, true
}

func handleLockListOut(ctx *context.Context, repo *repo_model.Repository, lock *git_model.LFSLock, err error) {
	if err != nil {
		if git_model.IsErrLFSLockNotExist(err) {
			ctx.JSON(http.StatusOK, api.LFSLockList{
				Locks: []*api.LFSLock{},
			})
			return
		}
		ctx.JSON(http.StatusInternalServerError, api.LFSLockError{
			Message: "unable to list locks : Internal Server Error",
		})
		return
	}
	if repo.ID != lock.RepoID {
		ctx.JSON(http.StatusOK, api.LFSLockList{
			Locks: []*api.LFSLock{},
		})
		return
	}
	ctx.JSON(http.StatusOK, api.LFSLockList{
		Locks: []*api.LFSLock{convert.ToLFSLock(ctx, lock)},
	})
}

// GetListLockHandler list locks
func GetListLockHandler(ctx *context.Context) {
	repository := getAuthenticatedRepository(ctx, getRequestContext(ctx), true, perm_model.AccessModeRead, auth_model.Read)
	if repository == nil {
		return
	}
	repository.MustOwner(ctx)

	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)

	id := ctx.FormString("id")
	if id != "" { // Case where we request a specific id
		v, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			ctx.JSON(http.StatusBadRequest, api.LFSLockError{
				Message: "bad request : " + err.Error(),
			})
			return
		}
		lock, err := git_model.GetLFSLockByIDAndRepo(ctx, v, repository.ID)
		if err != nil && !git_model.IsErrLFSLockNotExist(err) {
			log.Error("Unable to get lock with ID[%s]: Error: %v", v, err)
		}
		handleLockListOut(ctx, repository, lock, err)
		return
	}

	path := ctx.FormString("path")
	if path != "" { // Case where we request a specific id
		lock, err := git_model.GetLFSLock(ctx, repository, path)
		if err != nil && !git_model.IsErrLFSLockNotExist(err) {
			log.Error("Unable to get lock for repository %-v with path %s: Error: %v", repository, path, err)
		}
		handleLockListOut(ctx, repository, lock, err)
		return
	}

	lockList, next, ok := listLocks(ctx, repository.ID, ctx.FormInt("cursor"), ctx.FormInt("limit"))
	if !ok {
		return
	}
	lockListAPI := make([]*api.LFSLock, len(lockList))
	for i, lock := range lockList {
		lockListAPI[i] = convert.ToLFSLock(ctx, lock)
	}
	ctx.JSON(http.StatusOK, api.LFSLockList{
		Locks: lockListAPI,
		Next:  next,
	})
}

// PostLockHandler create lock
func PostLockHandler(ctx *context.Context) {
	repository := getAuthenticatedRepository(ctx, getRequestContext(ctx), true, perm_model.AccessModeWrite, auth_model.Write)
	if repository == nil {
		return
	}
	repository.MustOwner(ctx)

	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)

	var req api.LFSLockRequest
	if err := decodeJSON(ctx.Req, &req); err != nil {
		log.Warn("Failed to decode lock request as json. Error: %v", err)
		writeStatus(ctx, http.StatusBadRequest)
		return
	}

	lock, err := git_model.CreateLFSLock(ctx, repository, &git_model.LFSLock{
		Path:    req.Path,
		OwnerID: ctx.Doer.ID,
	})
	if err != nil {
		if git_model.IsErrLFSLockAlreadyExist(err) {
			ctx.JSON(http.StatusConflict, api.LFSLockError{
				Lock:    convert.ToLFSLock(ctx, lock),
				Message: "already created lock",
			})
			return
		}
		if errors.Is(err, util.ErrInvalidArgument) {
			ctx.JSON(http.StatusBadRequest, api.LFSLockError{Message: err.Error()})
			return
		}
		log.Error("Unable to CreateLFSLock in repository %-v at %s for user %-v: Error: %v", repository, req.Path, ctx.Doer, err)
		ctx.JSON(http.StatusInternalServerError, api.LFSLockError{
			Message: "internal server error : Internal Server Error",
		})
		return
	}
	ctx.JSON(http.StatusCreated, api.LFSLockResponse{Lock: convert.ToLFSLock(ctx, lock)})
}

// VerifyLockHandler list locks for verification
func VerifyLockHandler(ctx *context.Context) {
	repository := getAuthenticatedRepository(ctx, getRequestContext(ctx), true, perm_model.AccessModeWrite, auth_model.Read)
	if repository == nil {
		return
	}
	repository.MustOwner(ctx)

	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)

	// git-lfs sends the cursor and the limit in the body, the query parameters are kept for compatibility
	var req api.LFSLockVerifyRequest
	if err := decodeJSON(ctx.Req, &req); err != nil && ctx.Req.ContentLength > 0 {
		log.Warn("Failed to decode lock verify request as json. Error: %v", err)
		writeStatus(ctx, http.StatusBadRequest)
		return
	}
	cursor, _ := strconv.Atoi(cmp.Or(req.Cursor, ctx.FormString("cursor")))
	lockList, next, ok := listLocks(ctx, repository.ID, cursor, cmp.Or(req.Limit, ctx.FormInt("limit")))
	if !ok {
		return
	}
	lockOursListAPI := make([]*api.LFSLock, 0, len(lockList))
	lockTheirsListAPI := make([]*api.LFSLock, 0, len(lockList))
	for _, l := range lockList {
		if l.OwnerID == ctx.Doer.ID {
			lockOursListAPI = append(lockOursListAPI, convert.ToLFSLock(ctx, l))
		} else {
			lockTheirsListAPI = append(lockTheirsListAPI, convert.ToLFSLock(ctx, l))
		}
	}
	ctx.JSON(http.StatusOK, api.LFSLockListVerify{
		Ours:   lockOursListAPI,
		Theirs: lockTheirsListAPI,
		Next:   next,
	})
}

// UnLockHandler delete locks
func UnLockHandler(ctx *context.Context) {
	repository := getAuthenticatedRepository(ctx, getRequestContext(ctx), true, perm_model.AccessModeWrite, auth_model.Write)
	if repository == nil {
		return
	}
	repository.MustOwner(ctx)

	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)

	var req api.LFSLockDeleteRequest
	if err := decodeJSON(ctx.Req, &req); err != nil {
		log.Warn("Failed to decode lock request as json. Error: %v", err)
		writeStatus(ctx, http.StatusBadRequest)
		return
	}

	lock, err := git_model.DeleteLFSLockByID(ctx, ctx.PathParamInt64("lid"), repository, ctx.Doer, req.Force)
	if err != nil {
		log.Error("Unable to DeleteLFSLockByID[%d] by user %-v with force %t: Error: %v", ctx.PathParamInt64("lid"), ctx.Doer, req.Force, err)
		ctx.JSON(http.StatusInternalServerError, api.LFSLockError{
			Message: "unable to delete lock : Internal Server Error",
		})
		return
	}
	ctx.JSON(http.StatusOK, api.LFSLockResponse{Lock: convert.ToLFSLock(ctx, lock)})
}
