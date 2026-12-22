// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"html/template"
	"net/http"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	repo_service "gitea.dev/services/repository"
)

const (
	tplSettingsKeys templates.TplName = "user/settings/keys"
)

// Keys render user's SSH/GPG public keys page
func Keys(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageSSHKeys, setting.UserFeatureManageGPGKeys) {
		ctx.NotFound()
		return
	}

	ctx.Data["PageIsSettingsKeys"] = true
	ctx.Data["BuiltinSSH"] = setting.SSH.StartBuiltinServer
	ctx.Data["AllowPrincipals"] = setting.SSH.AuthorizedPrincipalsEnabled

	loadKeysData(ctx)
	if ctx.Written() {
		return
	}

	ctx.HTML(http.StatusOK, tplSettingsKeys)
}

// KeysPost response for change user's SSH/GPG keys
func KeysPost(ctx *context.Context) {
	// TODO: REFACTOR-RENDER-WITH-ERR: form-fetch-action cannot just show a JSON error: GPG errors must reveal signing instructions and a signature input.
	form := web.GetForm[*forms.AddKeyForm](ctx)
	ctx.Data["PageIsSettingsKeys"] = true
	ctx.Data["BuiltinSSH"] = setting.SSH.StartBuiltinServer
	ctx.Data["AllowPrincipals"] = setting.SSH.AuthorizedPrincipalsEnabled

	if ctx.HasError() {
		loadKeysData(ctx)
		if ctx.Written() {
			return
		}

		ctx.HTML(http.StatusOK, tplSettingsKeys)
		return
	}
	switch form.Type {
	case "principal":
		content, err := asymkey_model.CheckPrincipalKeyString(ctx, ctx.Doer, form.Content)
		if err != nil {
			if db.IsErrSSHDisabled(err) {
				ctx.Flash.Info(ctx.Tr("settings.ssh_disabled"))
			} else {
				ctx.Flash.Error(ctx.Tr("form.invalid_ssh_principal", err.Error()))
			}
			ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
			return
		}
		key, err := asymkey_service.AddPrincipalKey(ctx, ctx.Doer.ID, content, 0)
		if err != nil {
			ctx.Data["HasPrincipalError"] = true
			switch {
			case asymkey_model.IsErrKeyAlreadyExist(err), asymkey_model.IsErrKeyNameAlreadyUsed(err):
				loadKeysData(ctx)
				if ctx.Written() {
					return
				}

				ctx.Data["Err_Content"] = true
				ctx.RenderWithErrDeprecated(ctx.Tr("settings.ssh_principal_been_used"), tplSettingsKeys, &form)
			default:
				ctx.ServerErrorAuto(err)
			}
			return
		}

		audit.Record(ctx, audit_model.UserKeyPrincipalAdd, ctx.Doer, "key", key.Name)

		ctx.Flash.Success(ctx.Tr("settings.add_principal_success", form.Content))
		ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
	case "gpg":
		if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageGPGKeys) {
			ctx.NotFound()
			return
		}

		token := asymkey_model.VerificationToken(ctx.Doer, 1)
		lastToken := asymkey_model.VerificationToken(ctx.Doer, 0)

		keys, err := asymkey_model.AddGPGKey(ctx, ctx.Doer.ID, form.Content, token, form.Signature)
		if err != nil && asymkey_model.IsErrGPGInvalidTokenSignature(err) {
			keys, err = asymkey_model.AddGPGKey(ctx, ctx.Doer.ID, form.Content, lastToken, form.Signature)
		}
		if err != nil {
			ctx.Data["HasGPGError"] = true
			var errInvalidTokenSignature asymkey_model.ErrGPGInvalidTokenSignature
			var errNoEmailFound asymkey_model.ErrGPGNoEmailFound
			switch {
			case asymkey_model.IsErrGPGKeyParsing(err):
				ctx.Flash.Error(ctx.Tr("form.invalid_gpg_key", err.Error()))
				ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
			case asymkey_model.IsErrGPGKeyIDAlreadyUsed(err):
				loadKeysData(ctx)
				if ctx.Written() {
					return
				}

				ctx.Data["Err_Content"] = true
				ctx.RenderWithErrDeprecated(ctx.Tr("settings.gpg_key_id_used"), tplSettingsKeys, &form)
			case errors.As(err, &errInvalidTokenSignature):
				loadKeysData(ctx)
				if ctx.Written() {
					return
				}
				ctx.Data["Err_Content"] = true
				ctx.Data["Err_Signature"] = true
				keyID := errInvalidTokenSignature.ID
				ctx.Data["KeyID"] = keyID
				ctx.Data["PaddedKeyID"] = asymkey_model.PaddedKeyID(keyID)
				ctx.RenderWithErrDeprecated(gpgInvalidTokenSignatureMessage(ctx, err), tplSettingsKeys, &form)
			case errors.As(err, &errNoEmailFound):
				loadKeysData(ctx)
				if ctx.Written() {
					return
				}

				ctx.Data["Err_Content"] = true
				ctx.Data["Err_Signature"] = true
				keyID := errNoEmailFound.ID
				ctx.Data["KeyID"] = keyID
				ctx.Data["PaddedKeyID"] = asymkey_model.PaddedKeyID(keyID)
				ctx.RenderWithErrDeprecated(ctx.Tr("settings.gpg_no_key_email_found"), tplSettingsKeys, &form)
			default:
				ctx.ServerErrorAuto(err)
			}
			return
		}
		keyIDs := ""
		for _, key := range keys {
			keyIDs += key.KeyID
			keyIDs += ", "

			audit.Record(ctx, audit_model.UserKeyGPGAdd, ctx.Doer, "gpg_key_id", key.KeyID)
		}
		if len(keyIDs) > 0 {
			keyIDs = keyIDs[:len(keyIDs)-2]
		}
		ctx.Flash.Success(ctx.Tr("settings.add_gpg_key_success", keyIDs))
		ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
	case "verify_gpg":
		token := asymkey_model.VerificationToken(ctx.Doer, 1)
		lastToken := asymkey_model.VerificationToken(ctx.Doer, 0)

		keyID, err := asymkey_model.VerifyGPGKey(ctx, ctx.Doer.ID, form.KeyID, token, form.Signature)
		if err != nil && asymkey_model.IsErrGPGInvalidTokenSignature(err) {
			keyID, err = asymkey_model.VerifyGPGKey(ctx, ctx.Doer.ID, form.KeyID, lastToken, form.Signature)
		}
		if err != nil {
			ctx.Data["HasGPGVerifyError"] = true
			var errInvalidTokenSignature asymkey_model.ErrGPGInvalidTokenSignature
			switch {
			case errors.As(err, &errInvalidTokenSignature):
				loadKeysData(ctx)
				if ctx.Written() {
					return
				}
				ctx.Data["VerifyingID"] = form.KeyID
				ctx.Data["Err_Signature"] = true
				keyID := errInvalidTokenSignature.ID
				ctx.Data["KeyID"] = keyID
				ctx.Data["PaddedKeyID"] = asymkey_model.PaddedKeyID(keyID)
				ctx.RenderWithErrDeprecated(gpgInvalidTokenSignatureMessage(ctx, err), tplSettingsKeys, &form)
			default:
				ctx.ServerErrorAuto(err)
			}
			return
		}
		ctx.Flash.Success(ctx.Tr("settings.verify_gpg_key_success", keyID))
		ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
	case "ssh", "verify_ssh":
		if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageSSHKeys) {
			ctx.NotFound()
			return
		}
		SSHKeysPost(ctx, ctx.Doer, setting.AppSubURL+"/user/settings/keys")
	default:
		ctx.Flash.Warning("Function not implemented")
		ctx.Redirect(setting.AppSubURL + "/user/settings/keys")
	}
}

// renderSSHKeyError keeps the input in the forms of the user settings, the admin page of a bot only shows the error
func renderSSHKeyError(ctx *context.Context, owner *user_model.User, link string, msg template.HTML, errField string) {
	if owner.IsTypeBot() {
		ctx.Flash.Error(msg)
		ctx.Redirect(link)
		return
	}
	loadKeysData(ctx)
	if ctx.Written() {
		return
	}
	ctx.Data[errField] = true
	form := web.GetForm[*forms.AddKeyForm](ctx)
	ctx.RenderWithErrDeprecated(msg, tplSettingsKeys, &form)
}

// SSHKeysPost handles the forms of user/settings/keys_ssh.tmpl, link is the page to return to
func SSHKeysPost(ctx *context.Context, owner *user_model.User, link string) {
	form := web.GetForm[*forms.AddKeyForm](ctx)
	switch form.Type {
	case "ssh":
		content, err := asymkey_model.CheckPublicKeyString(form.Content)
		if err != nil {
			if db.IsErrSSHDisabled(err) {
				ctx.Flash.Info(ctx.Tr("settings.ssh_disabled"))
			} else if asymkey_model.IsErrKeyUnableVerify(err) {
				ctx.Flash.Info(ctx.Tr("form.unable_verify_ssh_key"))
			} else if err == asymkey_model.ErrKeyIsPrivate {
				ctx.Flash.Error(ctx.Tr("form.must_use_public_key"))
			} else {
				ctx.Flash.Error(ctx.Tr("form.invalid_ssh_key", err.Error()))
			}
			ctx.Redirect(link)
			return
		}

		key, err := asymkey_model.AddPublicKey(ctx, owner.ID, form.Title, content, 0, false)
		if err != nil {
			ctx.Data["HasSSHError"] = true
			switch {
			case asymkey_model.IsErrKeyAlreadyExist(err):
				renderSSHKeyError(ctx, owner, link, ctx.Tr("settings.ssh_key_been_used"), "Err_Content")
			case asymkey_model.IsErrKeyNameAlreadyUsed(err):
				renderSSHKeyError(ctx, owner, link, ctx.Tr("settings.ssh_key_name_used"), "Err_Title")
			case asymkey_model.IsErrKeyUnableVerify(err):
				ctx.Flash.Info(ctx.Tr("form.unable_verify_ssh_key"))
				ctx.Redirect(link)
			default:
				ctx.ServerErrorAuto(err)
			}
			return
		}

		audit.Record(ctx, audit_model.UserKeySSHAdd, owner, "fingerprint", key.Fingerprint)

		ctx.Flash.Success(ctx.Tr("settings.add_key_success", form.Title))
		ctx.Redirect(link)
	case "verify_ssh":
		token := asymkey_model.VerificationToken(owner, 1)
		lastToken := asymkey_model.VerificationToken(owner, 0)

		fingerprint, err := asymkey_model.VerifySSHKey(ctx, owner.ID, form.Fingerprint, token, form.Signature)
		if err != nil && asymkey_model.IsErrSSHInvalidTokenSignature(err) {
			fingerprint, err = asymkey_model.VerifySSHKey(ctx, owner.ID, form.Fingerprint, lastToken, form.Signature)
		}
		if err != nil {
			ctx.Data["HasSSHVerifyError"] = true
			var errInvalidTokenSignature asymkey_model.ErrSSHInvalidTokenSignature
			switch {
			case errors.As(err, &errInvalidTokenSignature):
				ctx.Data["Fingerprint"] = errInvalidTokenSignature.Fingerprint
				renderSSHKeyError(ctx, owner, link, ctx.Tr("settings.ssh_invalid_token_signature"), "Err_Signature")
			default:
				ctx.ServerErrorAuto(err)
			}
			return
		}
		ctx.Flash.Success(ctx.Tr("settings.verify_ssh_key_success", fingerprint))
		ctx.Redirect(link)

	default:
		ctx.Flash.Warning("Function not implemented")
		ctx.Redirect(link)
	}
}

// DeleteKey response for delete user's SSH/GPG key
func DeleteKey(ctx *context.Context) {
	switch ctx.FormString("type") {
	case "gpg":
		if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageGPGKeys) {
			ctx.JSONError("gpg keys setting is not allowed to be visited")
			return
		}
		key, err := asymkey_model.GetGPGKeyForUserByID(ctx, ctx.Doer.ID, ctx.FormInt64("id"))
		if err != nil && !asymkey_model.IsErrGPGKeyNotExist(err) {
			ctx.ServerErrorAuto(err)
			return
		}
		if err := asymkey_model.DeleteGPGKey(ctx, ctx.Doer, ctx.FormInt64("id")); err != nil {
			ctx.JSONError("Failed to delete PGP key")
			return
		}
		if key != nil {
			audit.Record(ctx, audit_model.UserKeyGPGRemove, ctx.Doer, "gpg_key_id", key.KeyID)
		}
		ctx.Flash.Success(ctx.Tr("settings.gpg_key_deletion_success"))
	case "ssh":
		if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageSSHKeys) {
			ctx.JSONError("ssh keys setting is not allowed to be visited")
			return
		}

		keyID := ctx.FormInt64("id")
		external, err := asymkey_model.PublicKeyIsExternallyManaged(ctx, keyID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if external {
			ctx.JSONError(ctx.Tr("settings.ssh_externally_managed"))
			return
		}
		if err := asymkey_service.DeletePublicKey(ctx, ctx.Doer, keyID); err != nil {
			ctx.JSONError("Failed to delete SSH key")
			return
		}
		ctx.Flash.Success(ctx.Tr("settings.ssh_key_deletion_success"))
	case "principal":
		if err := asymkey_service.DeletePublicKey(ctx, ctx.Doer, ctx.FormInt64("id")); err != nil {
			ctx.JSONError("Failed to delete SSH principal key")
			return
		}
		ctx.Flash.Success(ctx.Tr("settings.ssh_principal_deletion_success"))
	default:
		ctx.JSONError("unsupported key type")
		return
	}
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/keys")
}

// LoadSSHKeysData prepares user/settings/keys_ssh.tmpl, its forms and buttons post to keysLink
func LoadSSHKeysData(ctx *context.Context, owner *user_model.User, keysLink string) {
	keys, err := db.Find[asymkey_model.PublicKey](ctx, asymkey_model.FindPublicKeyOptions{
		OwnerID:    owner.ID,
		NotKeytype: asymkey_model.KeyTypePrincipal,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Keys"] = keys

	externalKeys := make([]bool, len(keys))
	if !owner.IsTypeBot() { // bots are local and can't sign in, so no source syncs their keys
		if externalKeys, err = asymkey_model.PublicKeysAreExternallyManaged(ctx, keys); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	ctx.Data["ExternalKeys"] = externalKeys

	ctx.Data["SSHKeysLink"] = keysLink
	ctx.Data["SSHKeysOwnerIsBot"] = owner.IsTypeBot()
	ctx.Data["DisableSSH"] = setting.SSH.Disabled
	ctx.Data["TokenToSign"] = asymkey_model.VerificationToken(owner, 1)
	ctx.Data["VerifyingFingerprint"] = ctx.FormString("verify_ssh")
}

func loadKeysData(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("settings.ssh_gpg_keys")
	LoadSSHKeysData(ctx, ctx.Doer, ctx.Link)
	if ctx.Written() {
		return
	}

	gpgkeys, err := db.Find[asymkey_model.GPGKey](ctx, asymkey_model.FindGPGKeyOptions{
		ListOptions: db.ListOptionsAll,
		OwnerID:     ctx.Doer.ID,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := asymkey_model.GPGKeyList(gpgkeys).LoadSubKeys(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["GPGKeys"] = gpgkeys

	principals, err := db.Find[asymkey_model.PublicKey](ctx, asymkey_model.FindPublicKeyOptions{
		ListOptions: db.ListOptionsAll,
		OwnerID:     ctx.Doer.ID,
		KeyTypes:    []asymkey_model.KeyType{asymkey_model.KeyTypePrincipal},
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Principals"] = principals

	ctx.Data["VerifyingID"] = ctx.FormString("verify_gpg")

	managedKeypair, err := user_model.GetSSHKeypairByOwner(ctx, ctx.Doer.ID)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["ManagedSSHKey"] = managedKeypair
}

func RegenerateSSHKeypair(ctx *context.Context) {
	if _, err := repo_service.RegenerateManagedSSHKey(ctx, ctx.Doer); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Flash.Success(ctx.Tr("settings.managed_ssh_generated"))
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/keys")
}

func gpgInvalidTokenSignatureMessage(ctx *context.Context, err error) template.HTML {
	if feature, ok := asymkey_model.GetGPGUnsupportedSignatureFeature(err); ok {
		return ctx.Tr("settings.gpg_unsupported_signature", feature)
	}
	return ctx.Tr("settings.gpg_invalid_token_signature")
}
