// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"net/http"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/perm"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/routers/common"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

func DeployKeys(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.settings.deploy_keys")
	ctx.Data["PageIsSettingsKeys"] = true
	ctx.Data["DisableSSH"] = setting.SSH.Disabled

	keys, err := db.Find[deploykey_model.DeployKey](ctx, deploykey_model.ListDeployKeysOptions{RepoID: ctx.Repo.Repository.ID})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["RepoDeployKeys"] = keys
	ctx.HTML(http.StatusOK, tplDeployKeys)
}

func DeployKeysPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.AddKeyForm](ctx)
	if form == nil {
		return
	}
	content, err := asymkey_model.CheckPublicKeyString(form.Content)
	if err != nil {
		if db.IsErrSSHDisabled(err) {
			ctx.JSONError(ctx.Tr("settings.ssh_disabled"))
		} else if asymkey_model.IsErrKeyUnableVerify(err) {
			ctx.JSONErrorWithField(ctx.Tr("form.unable_verify_ssh_key"), "content")
		} else if errors.Is(err, asymkey_model.ErrKeyIsPrivate) {
			ctx.JSONErrorWithField(ctx.Tr("form.must_use_public_key"), "content")
		} else {
			ctx.JSONErrorWithField(ctx.Tr("form.invalid_ssh_key", err.Error()), "content")
		}
		return
	}

	addDeployKey(ctx, deploykey_model.KeyTypeSSH, form.Title, content, form.IsWritable)
}

func addDeployKey(ctx *context.Context, keyType deploykey_model.KeyType, title, content string, isWritable bool) {
	expiresUnix, ok := common.ParseExpiresField(ctx)
	if !ok {
		return
	}

	key, err := deploykey_model.AddDeployKey(ctx, &deploykey_model.DeployKey{
		RepoID:      ctx.Repo.Repository.ID,
		KeyType:     keyType,
		Name:        title,
		Mode:        util.Iif(isWritable, perm.AccessModeWrite, perm.AccessModeRead),
		ExpiresUnix: expiresUnix,
	}, content)
	if err != nil {
		switch {
		case deploykey_model.IsErrDeployKeyAlreadyExist(err):
			ctx.JSONErrorWithField(ctx.Tr("repo.settings.key_been_used"), "content")
		case asymkey_model.IsErrKeyAlreadyExist(err):
			ctx.JSONErrorWithField(ctx.Tr("settings.ssh_key_been_used"), "content")
		case asymkey_model.IsErrKeyNameAlreadyUsed(err), deploykey_model.IsErrDeployKeyNameAlreadyUsed(err):
			ctx.JSONErrorWithField(ctx.Tr("repo.settings.key_name_used"), "title")
		default:
			ctx.ServerErrorAuto(err)
		}
		return
	}

	audit.Record(ctx, audit_model.RepositoryDeployKeyAdd, ctx.Repo.Repository, "deploy_key", key.Name)
	if key.IsKeyTypeToken() {
		common.FlashNewToken(ctx, key.Token)
	} else {
		ctx.Flash.Success(ctx.Tr("repo.settings.add_key_success", key.Name))
	}
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/settings/keys")
}

func DeleteDeployKey(ctx *context.Context) {
	key, err := asymkey_service.DeleteDeployKey(ctx, ctx.Repo.Repository, ctx.FormInt64("id"))
	if err != nil && !deploykey_model.IsErrDeployKeyNotExist(err) { // a key that is already gone leaves the caller with the state it asked for
		ctx.ServerErrorAuto(err)
		return
	}
	if key != nil {
		ctx.Flash.Success(ctx.Tr("repo.settings.deploy_key_deletion_success", key.Name))
	}
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/settings/keys")
}

func DeployKeyGenerateToken(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.AddDeployTokenForm](ctx)
	if form == nil {
		return
	}
	addDeployKey(ctx, deploykey_model.KeyTypeToken, form.Title, "", form.IsWritable)
}

func DeployKeyRegenerateToken(ctx *context.Context) {
	expiresUnix, ok := common.ParseExpiresField(ctx)
	if !ok {
		return
	}
	key, err := deploykey_model.RegenerateDeployKeyToken(ctx, ctx.Repo.Repository.ID, ctx.FormInt64("id"), expiresUnix)
	if err != nil {
		if deploykey_model.IsErrDeployKeyNotExist(err) {
			ctx.JSONErrorNotFound()
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}
	audit.Record(ctx, audit_model.RepositoryDeployKeyRegenerate, ctx.Repo.Repository, "deploy_key", key.Name)

	common.FlashNewToken(ctx, key.Token)
	ctx.JSONRedirect(ctx.Repo.RepoLink + "/settings/keys")
}
