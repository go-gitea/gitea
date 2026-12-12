// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package packages

import (
	"context"
	"errors"
	"fmt"
	"strings"

	packages_model "gitea.dev/models/packages"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/util"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// GeneratePGPKeyPair generates an ASCII-armored PGP private/public key pair.
func GeneratePGPKeyPair(comment string, cfg *packet.Config) (string, string, error) {
	e, err := openpgp.NewEntity("", comment, "", cfg)
	if err != nil {
		return "", "", err
	}

	var priv, pub strings.Builder
	w, err := armor.Encode(&priv, openpgp.PrivateKeyType, nil)
	if err != nil {
		return "", "", err
	}
	if err := e.SerializePrivate(w, nil); err != nil {
		return "", "", err
	}
	w.Close()

	w, err = armor.Encode(&pub, openpgp.PublicKeyType, nil)
	if err != nil {
		return "", "", err
	}
	if err := e.Serialize(w); err != nil {
		return "", "", err
	}
	w.Close()

	return priv.String(), pub.String(), nil
}

// DeleteAllPackageVersionFiles deletes every file belonging to a package version.
func DeleteAllPackageVersionFiles(ctx context.Context, versionID int64) error {
	pfs, err := packages_model.GetFilesByVersionID(ctx, versionID)
	if err != nil {
		return err
	}
	for _, pf := range pfs {
		if err := DeletePackageFile(ctx, pf); err != nil {
			return err
		}
	}
	return nil
}

// BuildArchSpecificRepositoryFiles rebuilds index files for a specific architecture (and all architectures when matching allArch).
func BuildArchSpecificRepositoryFiles(architecture, allArch string, getAllArchs func() ([]string, error), build func(arch string) error) error {
	architectures := container.SetOf(architecture)
	if architecture == allArch {
		additionalArchitectures, err := getAllArchs()
		if err != nil {
			return err
		}
		architectures.AddMultiple(additionalArchitectures...)
	}
	for arch := range architectures {
		if err := build(arch); err != nil {
			return err
		}
	}
	return nil
}

// GetOrCreateKeyPair gets the owner's key pair used to sign repository files,
// generating and storing it if it does not exist yet.
func GetOrCreateKeyPair(ctx context.Context, ownerID int64, settingKeyPriv, settingKeyPub string, generate func() (priv, pub string, err error)) (string, string, error) {
	priv, pub, err := getKeyPair(ctx, ownerID, settingKeyPriv, settingKeyPub)
	if err != nil || (priv != "" && pub != "") {
		return priv, pub, err
	}

	err = globallock.LockAndDo(ctx, fmt.Sprintf("pkg-keypair-%s-%d", settingKeyPriv, ownerID), func(ctx context.Context) error {
		priv, pub, err = getKeyPair(ctx, ownerID, settingKeyPriv, settingKeyPub) // re-read inside the lock, another request may have created it
		if err != nil || (priv != "" && pub != "") {
			return err
		}

		if priv, pub, err = generate(); err != nil {
			return err
		}

		if err := user_model.SetUserSetting(ctx, ownerID, settingKeyPriv, priv); err != nil {
			return err
		}
		return user_model.SetUserSetting(ctx, ownerID, settingKeyPub, pub)
	})
	if err != nil {
		return "", "", err
	}
	return priv, pub, nil
}

func getKeyPair(ctx context.Context, ownerID int64, settingKeyPriv, settingKeyPub string) (string, string, error) {
	priv, err := user_model.GetSetting(ctx, ownerID, settingKeyPriv)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return "", "", err
	}

	pub, err := user_model.GetSetting(ctx, ownerID, settingKeyPub)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return "", "", err
	}

	return priv, pub, nil
}
