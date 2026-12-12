// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package secrets

import (
	"context"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	secret_model "gitea.dev/models/secret"
)

func CreateOrUpdateSecret(ctx context.Context, scope actions_model.BelongingScope, name, data, description string) (*secret_model.Secret, bool, error) {
	if err := ValidateName(name); err != nil {
		return nil, false, err
	}

	s, err := db.Find[secret_model.Secret](ctx, secret_model.FindSecretsOptions{BelongingScope: scope, Name: name})
	if err != nil {
		return nil, false, err
	}

	if len(s) == 0 {
		s, err := secret_model.InsertEncryptedSecret(ctx, scope, name, data, description)
		if err != nil {
			return nil, false, err
		}
		return s, true, nil
	}

	if err := secret_model.UpdateSecret(ctx, s[0].ID, data, description); err != nil {
		return nil, false, err
	}

	return s[0], false, nil
}

func deleteSecretByOpts(ctx context.Context, opts secret_model.FindSecretsOptions) (*secret_model.Secret, error) {
	s, err := db.Find[secret_model.Secret](ctx, opts)
	if err != nil {
		return nil, err
	}
	if len(s) != 1 {
		return nil, secret_model.ErrSecretNotFound{}
	}
	_, err = db.DeleteByID[secret_model.Secret](ctx, s[0].ID)
	return s[0], err
}

func DeleteSecretByID(ctx context.Context, scope actions_model.BelongingScope, secretID int64) (*secret_model.Secret, error) {
	return deleteSecretByOpts(ctx, secret_model.FindSecretsOptions{BelongingScope: scope, SecretID: secretID})
}

func DeleteSecretByName(ctx context.Context, scope actions_model.BelongingScope, name string) (*secret_model.Secret, error) {
	return deleteSecretByOpts(ctx, secret_model.FindSecretsOptions{BelongingScope: scope, Name: name})
}
