// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	asymkey_model "gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/cachegroup"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/42wim/sshsig"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/github/smimesign/ietf-cms/protocol"
)

const (
	x509SignaturePrefix = "-----BEGIN SIGNED MESSAGE-----"
	// real signatures are a few KB, while the CMS parser takes quadratic time and recursion on nested input
	maxX509SignatureLength = 32 * 1024
	// real signatures carry the signer and a few CAs, while each certificate may cost a signature check when building the chain
	maxX509SignatureCertificates = 5
)

var (
	errX509Malformed = errors.New("malformed X.509 signature")
	errX509Untrusted = errors.New("untrusted X.509 certificate")
)

// ParseCommitWithSignature check if signature is good against keystore.
func ParseCommitWithSignature(ctx context.Context, c *git.Commit) *asymkey_model.CommitVerification {
	committer, err := user_model.GetUserByEmail(ctx, c.Committer.Email)
	if err != nil && !user_model.IsErrUserNotExist(err) {
		log.Error("GetUserByEmail: %v", err)
		return &asymkey_model.CommitVerification{
			Verified: false,
			Reason:   "gpg.error.no_committer_account", // this error is not right, but such error should seldom happen
		}
	}
	return ParseCommitWithSignatureCommitter(ctx, c, committer)
}

// ParseCommitWithSignatureCommitter parses a commit's GPG, SSH or X.509 signature.
// The caller guarantees that the committer user is related to the commit by checking its activated email addresses or no-reply address.
// If the commit is singed by an instance key, then committer can be nil.
// If the signature exists, even if committer is nil, the returned CommittingUser will be a non-nil fake user (e.g.: instance key)
func ParseCommitWithSignatureCommitter(ctx context.Context, c *git.Commit, committer *user_model.User) *asymkey_model.CommitVerification {
	// If no signature, just report the committer
	if c.Signature == nil {
		return &asymkey_model.CommitVerification{
			CommittingUser: committer,
			Verified:       false,
			Reason:         asymkey_model.VerificationReasonCommitNotSigned,
		}
	}
	// to support instance key, we need a fake committer user (not really needed, but legacy code accesses the committer without nil-check)
	if committer == nil {
		committer = &user_model.User{
			Name:  c.Committer.Name,
			Email: c.Committer.Email,
		}
	}
	if strings.HasPrefix(c.Signature.Signature, "-----BEGIN SSH SIGNATURE-----") {
		return parseCommitWithSSHSignature(ctx, c, committer)
	}
	if strings.HasPrefix(c.Signature.Signature, x509SignaturePrefix) {
		return parseCommitWithX509Signature(c, committer)
	}
	return parseCommitWithGPGSignature(ctx, c, committer)
}

func getInstanceCommitSignSettings(fmt string) *git.CommitSignSettings {
	settingFmt := util.IfZero(setting.Repository.Signing.SigningFormat, git.SigningKeyFormatOpenPGP)
	if settingFmt != fmt {
		return nil
	}
	if slices.Contains([]string{"", "default", "none"}, setting.Repository.Signing.SigningKey) {
		return nil
	}
	return &git.CommitSignSettings{
		Sign:   true,
		Name:   setting.Repository.Signing.SigningName,
		Email:  setting.Repository.Signing.SigningEmail,
		Format: fmt,
		KeyID:  setting.Repository.Signing.SigningKey,
	}
}

func getGitGlobalCommitSignSettings(fmt string) *git.CommitSignSettings {
	css := git.GlobalCommitSignSettings.Value()
	if css.Format != fmt || !css.Sign {
		return nil
	}
	return css
}

func parseCommitWithGPGSignature(ctx context.Context, c *git.Commit, committer *user_model.User) *asymkey_model.CommitVerification {
	// Parsing signature
	sig, err := asymkey_model.ExtractSignature(c.Signature.Signature)
	if err != nil { // Skipping failed to extract sign
		log.Error("SignatureRead err: %v", err)
		return &asymkey_model.CommitVerification{
			CommittingUser: committer,
			Verified:       false,
			Reason:         "gpg.error.extract_sign",
		}
	}

	keyID := asymkey_model.TryGetKeyIDFromSignature(sig)
	defaultReason := asymkey_model.NoKeyFound

	// First check if the sig has a keyID and if so just look at that
	if commitVerification := HashAndVerifyForKeyID(
		ctx,
		sig,
		c.Signature.Payload,
		committer,
		keyID,
		setting.AppName,
		""); commitVerification != nil {
		if commitVerification.Reason == asymkey_model.BadSignature {
			defaultReason = asymkey_model.BadSignature
		} else {
			return commitVerification
		}
	}

	// Now try to associate the signature with the committer, if present
	if committer.ID != 0 {
		keys, err := db.Find[asymkey_model.GPGKey](ctx, asymkey_model.FindGPGKeyOptions{
			OwnerID: committer.ID,
		})
		if err != nil { // Skipping failed to get gpg keys of user
			log.Error("ListGPGKeys: %v", err)
			return &asymkey_model.CommitVerification{
				CommittingUser: committer,
				Verified:       false,
				Reason:         "gpg.error.failed_retrieval_gpg_keys",
			}
		}

		if err := asymkey_model.GPGKeyList(keys).LoadSubKeys(ctx); err != nil {
			log.Error("LoadSubKeys: %v", err)
			return &asymkey_model.CommitVerification{
				CommittingUser: committer,
				Verified:       false,
				Reason:         "gpg.error.failed_retrieval_gpg_keys",
			}
		}

		for _, k := range keys {
			// Pre-check (& optimization) that emails attached to key can be attached to the committer email and can validate
			canValidate := false
			email := ""
			if k.Verified {
				canValidate = true
				email = c.Committer.Email
			}
			if !canValidate {
				for _, e := range k.Emails {
					if e.IsActivated && strings.EqualFold(e.Email, c.Committer.Email) {
						canValidate = true
						email = e.Email
						break
					}
				}
			}
			if !canValidate {
				continue // Skip this key
			}

			commitVerification := asymkey_model.HashAndVerifyWithSubKeysCommitVerification(sig, c.Signature.Payload, k, committer, committer, email)
			if commitVerification != nil {
				return commitVerification
			}
		}
	}

	if instanceSettings := getInstanceCommitSignSettings(git.SigningKeyFormatOpenPGP); instanceSettings != nil {
		if commitVerification := verifyCommitSignByGPGSettings(ctx, instanceSettings, sig, c.Signature.Payload, committer, keyID); commitVerification != nil {
			if commitVerification.Reason != asymkey_model.BadSignature {
				return commitVerification
			}
			defaultReason = commitVerification.Reason
		}
	}
	if globalSettings := getGitGlobalCommitSignSettings(git.SigningKeyFormatOpenPGP); globalSettings != nil {
		if commitVerification := verifyCommitSignByGPGSettings(ctx, globalSettings, sig, c.Signature.Payload, committer, keyID); commitVerification != nil {
			if commitVerification.Reason != asymkey_model.BadSignature {
				return commitVerification
			}
			defaultReason = commitVerification.Reason
		}
	}

	return &asymkey_model.CommitVerification{ // Default at this stage
		CommittingUser: committer,
		Verified:       false,
		Warning:        defaultReason != asymkey_model.NoKeyFound,
		Reason:         defaultReason,
		SigningKey:     &asymkey_model.GPGKey{KeyID: keyID},
	}
}

func checkKeyEmails(ctx context.Context, email string, keys ...*asymkey_model.GPGKey) (bool, string) {
	uid := int64(0)
	var userEmails []*user_model.EmailAddress
	var user *user_model.User
	for _, key := range keys {
		for _, e := range key.Emails {
			if e.IsActivated && (email == "" || strings.EqualFold(e.Email, email)) {
				return true, e.Email
			}
		}
		if key.Verified && key.OwnerID != 0 {
			if uid != key.OwnerID {
				userEmails, _ = cache.GetWithContextCache(ctx, cachegroup.UserEmailAddresses, key.OwnerID, user_model.GetEmailAddresses)
				uid = key.OwnerID
				user, _ = cache.GetWithContextCache(ctx, cachegroup.User, uid, user_model.GetUserByID)
			}
			for _, e := range userEmails {
				if e.IsActivated && (email == "" || strings.EqualFold(e.Email, email)) {
					return true, e.Email
				}
			}
			if user != nil && strings.EqualFold(email, user.GetPlaceholderEmail()) {
				return true, user.GetPlaceholderEmail()
			}
		}
	}
	return false, email
}

func HashAndVerifyForKeyID(ctx context.Context, sig *packet.Signature, payload string, committer *user_model.User, keyID, name, email string) *asymkey_model.CommitVerification {
	if keyID == "" {
		return nil
	}
	keys, err := cache.GetWithContextCache(ctx, cachegroup.GPGKeyWithSubKeys, keyID, asymkey_model.FindGPGKeyWithSubKeys)
	if err != nil {
		log.Error("GetGPGKeysByKeyID: %v", err)
		return &asymkey_model.CommitVerification{
			CommittingUser: committer,
			Verified:       false,
			Reason:         "gpg.error.failed_retrieval_gpg_keys",
		}
	}
	if len(keys) == 0 {
		return nil
	}
	for _, key := range keys {
		var primaryKeys []*asymkey_model.GPGKey
		if key.PrimaryKeyID != "" {
			primaryKeys, err = cache.GetWithContextCache(ctx, cachegroup.GPGKeyWithSubKeys, key.PrimaryKeyID, asymkey_model.FindGPGKeyWithSubKeys)
			if err != nil {
				log.Error("GetGPGKeysByKeyID: %v", err)
				return &asymkey_model.CommitVerification{
					CommittingUser: committer,
					Verified:       false,
					Reason:         "gpg.error.failed_retrieval_gpg_keys",
				}
			}
		}

		activated, email := checkKeyEmails(ctx, email, append([]*asymkey_model.GPGKey{key}, primaryKeys...)...)
		if !activated {
			continue
		}

		signer := &user_model.User{
			Name:  name,
			Email: email,
		}
		if key.OwnerID > 0 {
			owner, err := cache.GetWithContextCache(ctx, cachegroup.User, key.OwnerID, user_model.GetUserByID)
			if err == nil {
				signer = owner
			} else if !user_model.IsErrUserNotExist(err) {
				log.Error("Failed to user_model.GetUserByID: %d for key ID: %d (%s) %v", key.OwnerID, key.ID, key.KeyID, err)
				return &asymkey_model.CommitVerification{
					CommittingUser: committer,
					Verified:       false,
					Reason:         "gpg.error.no_committer_account",
				}
			}
		}
		commitVerification := asymkey_model.HashAndVerifyWithSubKeysCommitVerification(sig, payload, key, committer, signer, email)
		if commitVerification != nil {
			return commitVerification
		}
	}
	// This is a bad situation ... We have a key id that is in our database but the signature doesn't match.
	return &asymkey_model.CommitVerification{
		CommittingUser: committer,
		Verified:       false,
		Warning:        true,
		Reason:         asymkey_model.BadSignature,
		SigningKey:     &asymkey_model.GPGKey{KeyID: keyID},
	}
}

func verifyCommitSignByGPGSettings(ctx context.Context, gpgSettings *git.CommitSignSettings, sig *packet.Signature, payload string, committer *user_model.User, keyID string) *asymkey_model.CommitVerification {
	// First try to find the key in the db
	if commitVerification := HashAndVerifyForKeyID(ctx, sig, payload, committer, gpgSettings.KeyID, gpgSettings.Name, gpgSettings.Email); commitVerification != nil {
		return commitVerification
	}

	// Otherwise we have to parse the key
	pubKeyContent, err := gpgSettings.PublicKeyContent(ctx)
	if err != nil {
		log.Error("gpgSettings.PublicKeyContent: %v", err)
		return nil
	}
	ekeys, err := asymkey_model.CheckArmoredGPGKeyString(pubKeyContent)
	if err != nil {
		log.Error("Unable to get default signing key: %v", err)
		return &asymkey_model.CommitVerification{
			CommittingUser: committer,
			Verified:       false,
			Reason:         "gpg.error.generate_hash",
		}
	}
	for _, ekey := range ekeys {
		pubkey := ekey.PrimaryKey
		content, err := asymkey_model.Base64EncPubKey(pubkey)
		if err != nil {
			return &asymkey_model.CommitVerification{
				CommittingUser: committer,
				Verified:       false,
				Reason:         "gpg.error.generate_hash",
			}
		}
		k := &asymkey_model.GPGKey{
			Content: content,
			CanSign: pubkey.CanSign(),
			KeyID:   pubkey.KeyIdString(),
		}
		for _, subKey := range ekey.Subkeys {
			content, err := asymkey_model.Base64EncPubKey(subKey.PublicKey)
			if err != nil {
				return &asymkey_model.CommitVerification{
					CommittingUser: committer,
					Verified:       false,
					Reason:         "gpg.error.generate_hash",
				}
			}
			k.SubsKey = append(k.SubsKey, &asymkey_model.GPGKey{
				Content: content,
				CanSign: subKey.PublicKey.CanSign(),
				KeyID:   subKey.PublicKey.KeyIdString(),
			})
		}
		if commitVerification := asymkey_model.HashAndVerifyWithSubKeysCommitVerification(sig, payload, k, committer, &user_model.User{
			Name:  gpgSettings.Name,
			Email: gpgSettings.Email,
		}, gpgSettings.Email); commitVerification != nil {
			return commitVerification
		}
		if keyID == k.KeyID {
			// This is a bad situation ... We have a key id that matches our default key but the signature doesn't match.
			return &asymkey_model.CommitVerification{
				CommittingUser: committer,
				Verified:       false,
				Warning:        true,
				Reason:         asymkey_model.BadSignature,
				SigningKey:     &asymkey_model.GPGKey{KeyID: keyID},
			}
		}
	}
	return nil
}

func verifyCommitSignBySSHSettings(c *git.Commit, committerUser, signerUser *user_model.User, committerGitEmail, publicKeyContent string) *asymkey_model.CommitVerification {
	fingerprint, err := asymkey_model.CalcFingerprint(publicKeyContent)
	if err != nil {
		log.Error("Error calculating the fingerprint public key %q, err: %v", publicKeyContent, err)
		return nil
	}
	sshPubKey := &asymkey_model.PublicKey{
		Verified:    true,
		Content:     publicKeyContent,
		Fingerprint: fingerprint,
		HasUsed:     true,
	}
	return verifyCommitSignBySSHPublicKey(c.Signature.Signature, c.Signature.Payload, sshPubKey, committerUser, signerUser, committerGitEmail)
}

// parseCommitWithSSHSignature check if signature is good against keystore.
func parseCommitWithSSHSignature(ctx context.Context, c *git.Commit, committerUser *user_model.User) *asymkey_model.CommitVerification {
	// Now try to associate the signature with the committer, if present
	if committerUser.ID != 0 {
		keys, err := db.Find[asymkey_model.PublicKey](ctx, asymkey_model.FindPublicKeyOptions{
			OwnerID:    committerUser.ID,
			NotKeytype: asymkey_model.KeyTypePrincipal,
		})
		if err != nil { // Skipping failed to get ssh keys of user
			log.Error("ListPublicKeys: %v", err)
			return &asymkey_model.CommitVerification{
				CommittingUser: committerUser,
				Verified:       false,
				Reason:         "gpg.error.failed_retrieval_gpg_keys",
			}
		}

		for _, k := range keys {
			if k.Verified {
				commitVerification := verifyCommitSignBySSHPublicKey(c.Signature.Signature, c.Signature.Payload, k, committerUser, committerUser, c.Committer.Email)
				if commitVerification != nil {
					return commitVerification
				}
			}
		}
	}

	// Try the pre-set trusted keys (for key-rotation purpose)
	// At the moment, we still use the SigningName&SigningEmail for the rotated keys.
	// Maybe in the future we can extend the key format to "ssh-xxx .... old-user@example.com" to support different signer emails.
	for _, k := range setting.Repository.Signing.TrustedSSHKeys {
		signerUser := &user_model.User{
			Name:  setting.Repository.Signing.SigningName,
			Email: setting.Repository.Signing.SigningEmail,
		}
		commitVerification := verifyCommitSignBySSHSettings(c, committerUser, signerUser, c.Committer.Email, k)
		if commitVerification != nil && commitVerification.Verified {
			return commitVerification
		}
	}

	// Try the configured instance-wide SSH public key
	if instanceSettings := getInstanceCommitSignSettings(git.SigningKeyFormatSSH); instanceSettings != nil {
		pubKeyContent, err := instanceSettings.PublicKeyContent(ctx)
		if err != nil {
			log.Error("commitSignSettings.PublicKeyContent: %v", err)
		} else {
			signerUser := &user_model.User{Name: instanceSettings.Name, Email: instanceSettings.Email}
			commitVerification := verifyCommitSignBySSHSettings(c, committerUser, signerUser, instanceSettings.Email, pubKeyContent)
			if commitVerification != nil && commitVerification.Verified {
				return commitVerification
			}
		}
	}

	return &asymkey_model.CommitVerification{
		CommittingUser: committerUser,
		Verified:       false,
		Reason:         asymkey_model.NoKeyFound,
	}
}

func verifyCommitSignBySSHPublicKey(sig, payload string, k *asymkey_model.PublicKey, committer, signer *user_model.User, email string) *asymkey_model.CommitVerification {
	if err := sshsig.Verify(strings.NewReader(payload), []byte(sig), []byte(k.Content), "git"); err != nil {
		return nil
	}

	return &asymkey_model.CommitVerification{ // Everything is ok
		CommittingUser: committer,
		Verified:       true,
		Reason:         fmt.Sprintf("%s / %s", signer.Name, k.Fingerprint),
		SigningUser:    signer,
		SigningSSHKey:  k,
		SigningEmail:   email,
	}
}

func parseCommitWithX509Signature(c *git.Commit, committer *user_model.User) *asymkey_model.CommitVerification {
	unverified := func(reason string, warning bool) *asymkey_model.CommitVerification {
		return &asymkey_model.CommitVerification{
			CommittingUser: committer,
			Verified:       false,
			Warning:        warning,
			Reason:         reason,
		}
	}

	roots := setting.Repository.Signing.TrustedX509CAPool
	if roots == nil {
		return unverified(asymkey_model.X509VerificationDisabled, false)
	}
	if committer.ID == 0 {
		return unverified("gpg.error.no_committer_account", false)
	}

	cert, err := verifyX509Signature(c.Signature.Signature, c.Signature.Payload, roots)
	if err != nil {
		log.Debug("Failed to verify the X.509 signature of commit %s: %v", c.ID, err)
		switch {
		case errors.Is(err, errX509Malformed):
			return unverified("gpg.error.extract_sign", false)
		case errors.Is(err, errX509Untrusted):
			return unverified(asymkey_model.X509UntrustedCertificate, false)
		}
		return unverified(asymkey_model.X509BadSignature, true)
	}
	emailIdx := slices.IndexFunc(cert.EmailAddresses, func(email string) bool { return strings.EqualFold(email, c.Committer.Email) })
	if emailIdx == -1 {
		return unverified(asymkey_model.X509EmailMismatch, false)
	}

	fingerprint := sha256.Sum256(cert.Raw)
	signingCert := &asymkey_model.SigningX509Cert{
		Issuer:      x509NameForDisplay(cert.Issuer),
		Fingerprint: hex.EncodeToString(fingerprint[:]),
	}
	return &asymkey_model.CommitVerification{
		CommittingUser: committer,
		Verified:       true,
		// mailbox-validated certificates may have no common name
		Reason:          fmt.Sprintf("%s / %s", committer.Name, util.IfZero(cert.Subject.CommonName, cert.EmailAddresses[emailIdx])),
		SigningUser:     committer,
		SigningX509Cert: signingCert,
		SigningEmail:    c.Committer.Email,
	}
}

// verifyX509Signature verifies a detached CMS signature (as written by gpgsm or smimesign) and returns the signer's certificate
func verifyX509Signature(signature, payload string, roots *x509.CertPool) (cert *x509.Certificate, err error) {
	// the CMS parser panics on some truncated input, and the signature comes from whoever pushed the commit
	defer func() {
		if r := recover(); r != nil {
			cert, err = nil, fmt.Errorf("%w: %v", errX509Malformed, r)
		}
	}()

	if len(signature) > maxX509SignatureLength {
		return nil, fmt.Errorf("%w: signature too large", errX509Malformed)
	}
	block, _ := pem.Decode([]byte(signature))
	if block == nil || block.Type != "SIGNED MESSAGE" {
		return nil, fmt.Errorf("%w: no PEM encoded CMS signature", errX509Malformed)
	}
	contentInfo, err := protocol.ParseContentInfo(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Malformed, err)
	}
	signedData, err := contentInfo.SignedDataContent()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Malformed, err)
	}
	if len(signedData.SignerInfos) != 1 || signedData.EncapContentInfo.EContent.Bytes != nil {
		return nil, fmt.Errorf("%w: expected a detached signature by one signer", errX509Malformed)
	}
	if len(signedData.Certificates) > maxX509SignatureCertificates {
		return nil, fmt.Errorf("%w: too many certificates", errX509Malformed)
	}
	signer := signedData.SignerInfos[0]
	certs, err := signedData.X509Certificates()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Malformed, err)
	}
	cert, err = signer.FindCertificate(certs)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Malformed, err)
	}
	if err = checkX509SignerSignature(signedData, signer, cert, []byte(payload)); err != nil {
		return nil, err
	}

	// checked apart from the signature, as the platform verifiers used for "system" return untyped errors
	intermediates := x509.NewCertPool()
	for _, c := range certs {
		intermediates.AddCert(c)
	}
	// the signer asserts the signing time, using it keeps commits verified after their certificate expires
	signingTime, err := signer.GetSigningTimeAttribute()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Malformed, err)
	}
	if _, err = cert.Verify(x509.VerifyOptions{
		Intermediates: intermediates,
		Roots:         roots,
		CurrentTime:   signingTime,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
	}); err != nil {
		return nil, fmt.Errorf("%w: %w", errX509Untrusted, err)
	}
	// x509.Verify ignores the key usage, which RFC 8550 requires to allow signing when present
	if cert.KeyUsage != 0 && cert.KeyUsage&(x509.KeyUsageDigitalSignature|x509.KeyUsageContentCommitment) == 0 {
		return nil, fmt.Errorf("%w: key usage does not allow signing", errX509Untrusted)
	}
	return cert, nil
}

// checkX509SignerSignature checks that the signer's key signed the payload, following RFC 5652 section 5.4
func checkX509SignerSignature(signedData *protocol.SignedData, signer protocol.SignerInfo, cert *x509.Certificate, payload []byte) error {
	signed := payload
	if signer.SignedAttrs != nil {
		contentType, err := signer.GetContentTypeAttribute()
		if err != nil || !contentType.Equal(signedData.EncapContentInfo.EContentType) {
			return fmt.Errorf("%w: invalid content type attribute", errX509Malformed)
		}
		hash, err := signer.Hash()
		if err != nil || !hash.Available() {
			return fmt.Errorf("%w: unsupported digest algorithm", errX509Malformed)
		}
		digest, err := signer.GetMessageDigestAttribute()
		if err != nil {
			return fmt.Errorf("%w: %w", errX509Malformed, err)
		}
		h := hash.New()
		_, _ = h.Write(payload)
		if !bytes.Equal(digest, h.Sum(nil)) {
			return errors.New("message digest mismatch")
		}
		if signed, err = signer.SignedAttrs.MarshaledForVerification(); err != nil {
			return fmt.Errorf("%w: %w", errX509Malformed, err)
		}
	} else if !signedData.EncapContentInfo.IsTypeData() {
		return fmt.Errorf("%w: missing signed attributes", errX509Malformed)
	}
	algorithm := signer.X509SignatureAlgorithm()
	if algorithm == x509.UnknownSignatureAlgorithm {
		return fmt.Errorf("%w: unsupported signature algorithm", errX509Malformed)
	}
	return cert.CheckSignature(algorithm, signed, signer.Signature)
}

// x509NameForDisplay shows the common name and organization of a certificate name, as GitHub does
func x509NameForDisplay(name pkix.Name) string {
	var parts []string
	if name.CommonName != "" {
		parts = append(parts, "CN="+name.CommonName)
	}
	for _, org := range name.Organization {
		parts = append(parts, "O="+org)
	}
	if len(parts) == 0 {
		return name.String()
	}
	return strings.Join(parts, ", ")
}
