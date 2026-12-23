// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	asymkey_model "gitea.dev/models/asymkey"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	cms "github.com/github/smimesign/ietf-cms"
	"github.com/github/smimesign/ietf-cms/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommitSignSettings(t *testing.T) {
	defer test.MockVariableValue(&setting.Repository.Signing.SigningFormat)()
	defer test.MockVariableValue(&setting.Repository.Signing.SigningKey, "any-content")()

	t.Run("InstanceSettings", func(t *testing.T) {
		setting.Repository.Signing.SigningFormat = ""
		css := getInstanceCommitSignSettings(git.SigningKeyFormatOpenPGP)
		assert.NotNil(t, css)
		assert.Equal(t, git.SigningKeyFormatOpenPGP, css.Format)
		css = getInstanceCommitSignSettings(git.SigningKeyFormatSSH)
		assert.Nil(t, css)

		setting.Repository.Signing.SigningFormat = git.SigningKeyFormatOpenPGP
		css = getInstanceCommitSignSettings(git.SigningKeyFormatOpenPGP)
		assert.NotNil(t, css)
		assert.Equal(t, git.SigningKeyFormatOpenPGP, css.Format)

		setting.Repository.Signing.SigningFormat = git.SigningKeyFormatSSH
		css = getInstanceCommitSignSettings(git.SigningKeyFormatSSH)
		assert.NotNil(t, css)
		assert.Equal(t, git.SigningKeyFormatSSH, css.Format)
		css = getInstanceCommitSignSettings(git.SigningKeyFormatOpenPGP)
		assert.Nil(t, css)
	})

	t.Run("GitGlobalSettings", func(t *testing.T) {
		css := git.GlobalCommitSignSettings.Value()
		assert.False(t, css.Sign)
		assert.Equal(t, git.SigningKeyFormatOpenPGP, css.Format)
		css = getGitGlobalCommitSignSettings(git.SigningKeyFormatOpenPGP)
		assert.Nil(t, css)
	})
}

func TestParseCommitWithSSHSignature(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// Here we only need to do some tests that "tests/integration/gpg_ssh_git_test.go" doesn't cover

	// -----BEGIN OPENSSH PRIVATE KEY-----
	// b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW
	// QyNTUxOQAAACC6T6zF0oPak8dOIzzT1kXB7LrcsVo04SKc3GjuvMllZwAAAJgy08upMtPL
	// qQAAAAtzc2gtZWQyNTUxOQAAACC6T6zF0oPak8dOIzzT1kXB7LrcsVo04SKc3GjuvMllZw
	// AAAEDWqPHTH51xb4hy1y1f1VeWL/2A9Q0b6atOyv5fx8x5prpPrMXSg9qTx04jPNPWRcHs
	// utyxWjThIpzcaO68yWVnAAAAEXVzZXIyQGV4YW1wbGUuY29tAQIDBA==
	// -----END OPENSSH PRIVATE KEY-----
	sshPubKey, err := asymkey_model.AddPublicKey(t.Context(), 999, "user-ssh-key-any-name", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILpPrMXSg9qTx04jPNPWRcHsutyxWjThIpzcaO68yWVn", 0, false, "")
	require.NoError(t, err)
	_, err = db.GetEngine(t.Context()).ID(sshPubKey.ID).Cols("verified").Update(&asymkey_model.PublicKey{Verified: true})
	require.NoError(t, err)

	t.Run("UserSSHKey", func(t *testing.T) {
		commit, err := git.CommitFromReader(git.Sha1ObjectFormat.EmptyObjectID(), strings.NewReader(`tree a3b1fad553e0f9a2b4a58327bebde36c7da75aa2
author user2 <user2@example.com> 1752194028 -0700
committer user2 <user2@example.com> 1752194028 -0700
gpgsig -----BEGIN SSH SIGNATURE-----
 U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAguk+sxdKD2pPHTiM809ZFwey63L
 FaNOEinNxo7rzJZWcAAAADZ2l0AAAAAAAAAAZzaGE1MTIAAABTAAAAC3NzaC1lZDI1NTE5
 AAAAQBfX+6mcKZBnXckwHcBFqRuXMD3vTKi1yv5wgrqIxTyr2LWB97xxmO92cvjsr0POQ2
 2YA7mQS510Cg2s1uU1XAk=
 -----END SSH SIGNATURE-----

init project
`))
		require.NoError(t, err)

		// the committingUser is guaranteed by the caller, parseCommitWithSSHSignature doesn't do any more checks
		committingUser := &user_model.User{ID: 999, Name: "user-x"}
		ret := parseCommitWithSSHSignature(t.Context(), commit, committingUser)
		require.NotNil(t, ret)
		assert.True(t, ret.Verified)
		assert.Equal(t, committingUser.Name+" / "+sshPubKey.Fingerprint, ret.Reason)
		assert.False(t, ret.Warning)
		assert.Equal(t, committingUser, ret.SigningUser)
		assert.Equal(t, committingUser, ret.CommittingUser)
		assert.Equal(t, sshPubKey.ID, ret.SigningSSHKey.ID)
	})

	t.Run("TrustedSSHKey", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Repository.Signing.SigningName, "gitea")()
		defer test.MockVariableValue(&setting.Repository.Signing.SigningEmail, "gitea@fake.local")()
		defer test.MockVariableValue(&setting.Repository.Signing.TrustedSSHKeys, []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIH6Y4idVaW3E+bLw1uqoAfJD7o5Siu+HqS51E9oQLPE9"})()

		commit, err := git.CommitFromReader(git.Sha1ObjectFormat.EmptyObjectID(), strings.NewReader(`tree 9a93ffa76e8b72bdb6431910b3a506fa2b39f42e
author User Two <user2@example.com> 1749230009 +0200
committer User Two <user2@example.com> 1749230009 +0200
gpgsig -----BEGIN SSH SIGNATURE-----
 U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgfpjiJ1VpbcT5svDW6qgB8kPujl
 KK74epLnUT2hAs8T0AAAADZ2l0AAAAAAAAAAZzaGE1MTIAAABTAAAAC3NzaC1lZDI1NTE5
 AAAAQDX2t2iHuuLxEWHLJetYXKsgayv3c43r0pJNfAzdLN55Q65pC5M7rG6++gT2bxcpOu
 Y6EXbpLqia9sunEF3+LQY=
 -----END SSH SIGNATURE-----

Initial commit with signed file
`))
		require.NoError(t, err)
		committingUser := &user_model.User{
			ID:    2,
			Name:  "User Two",
			Email: "user2@example.com",
		}
		ret := parseCommitWithSSHSignature(t.Context(), commit, committingUser)
		require.NotNil(t, ret)
		assert.True(t, ret.Verified)
		assert.False(t, ret.Warning)
		assert.Equal(t, committingUser, ret.CommittingUser)
		if assert.NotNil(t, ret.SigningUser) {
			assert.Equal(t, "gitea", ret.SigningUser.Name)
			assert.Equal(t, "gitea@fake.local", ret.SigningUser.Email)
		}
	})
}

func TestParseCommitWithX509Signature(t *testing.T) {
	committer := &user_model.User{ID: 2, Name: "user2"}

	t.Run("GpgsmExpired", func(t *testing.T) {
		trust, err := setting.ParseX509Trust([]byte(`-----BEGIN CERTIFICATE-----
MIIDCjCCAfKgAwIBAgIUU5maHGrByide4kaCA9q08MlJoX0wDQYJKoZIhvcNAQEL
BQAwHTEbMBkGA1UEAwwSR2l0ZWEgVGVzdCBSb290IENBMB4XDTE5MDEwMTAwMDAw
MFoXDTQwMDEwMTAwMDAwMFowHTEbMBkGA1UEAwwSR2l0ZWEgVGVzdCBSb290IENB
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAg5xNi1C15Ok2y9skI4cW
56d0f27pReU6HImz+34G0MlXmK4f2aOeNi0uyYm/tazkDscNuCAmbEztjPOwV17W
JINGp7hbOGd3E4xd5fKtnoxXyoCoSW1+czUe2riY3I4//RUZH+Z8Vbr6whK8F0da
wGV++6p/uWCO4uG5GqS86p6eAWCWPXYcBagmLGHp49Z2w/TruH+K1eDdTrrvEbQl
dwzZxpaGgJEigyy00I1Ku3snSEmpYIIEKuxrpWASyN1/Uf4XAjkFZYbHyRaUW+8Y
fx0QNR234pRTfcl+JsU+ks96CEeVuE+MppyWzAAzcmxnu4MkKz9Mq71y1o3+BiOh
SQIDAQABo0IwQDAPBgNVHRMBAf8EBTADAQH/MA4GA1UdDwEB/wQEAwIBBjAdBgNV
HQ4EFgQUvu6PuG4eY4hWSxQGeGt2cYhdmj0wDQYJKoZIhvcNAQELBQADggEBAHNr
Bap2TGPsacEUaI3ZrjUtbrWBfpb4OmXMc6Zda67vt9gpZVuKoqK/Tnfyl4XTxy0L
r8lqv7pPD2H70Sn44qMMIPGcv8F8fDg4DoCAxkMESFqNnRGJESzu6Qx7yOPLzizA
JkGQB/HPfUxJl/lCbIQulqNeHd/B0F4PEm1EFHKuf6fnRzgqMfBWtysMq3B3Ak03
a6MriSqOoSqRtcq5J74tny+Zx6jxBCRlle03CVk/yR6a1dDvzVXVXzrvICYrLfOi
FKRAXVGsSvF6Wxt9YS1kfA1h1lfPb1vxTfYsRJ+UfXo+1TyRhKU5MBUkCbYFYehV
cs6m/LQpxaD6hbpyIUA=
-----END CERTIFICATE-----`))
		require.NoError(t, err)
		defer test.MockVariableValue(&setting.Repository.Signing.TrustedX509, trust)()
		commit, err := git.CommitFromReader(git.Sha1ObjectFormat.EmptyObjectID(), strings.NewReader(`tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904
author User Two <user2@example.com> 1591012800 +0000
committer User Two <user2@example.com> 1591012800 +0000
gpgsig -----BEGIN SIGNED MESSAGE-----
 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
 -----END SIGNED MESSAGE-----

signed in 2020
`))
		require.NoError(t, err)
		ret := ParseCommitWithSignatureCommitter(t.Context(), commit, committer)
		require.True(t, ret.Verified, ret.Reason)
		assert.Equal(t, "user2 / User Two", ret.Reason)
		assert.Equal(t, committer, ret.SigningUser)
		assert.Equal(t, "user2@example.com", ret.SigningEmail)
		assert.Equal(t, "CN=Gitea Test Email CA", ret.SigningX509Cert.Issuer)
		assert.Equal(t, "45cbc9d4c29f39b2f1495a551763942d0b2d0fbb795abedaa001828b74c621bf", ret.SigningX509Cert.Fingerprint)
	})

	ca, caKey := newTestX509Cert(t, nil, nil, 0)
	leaf, leafKey := newTestX509Cert(t, ca, caKey, x509.KeyUsageDigitalSignature, x509.ExtKeyUsageEmailProtection)
	trust := &setting.X509Trust{Roots: x509.NewCertPool()}
	trust.Roots.AddCert(ca)
	const payload = "message"
	signature := signTestX509(t, payload, leaf, leafKey)

	type input struct {
		trust          *setting.X509Trust
		committer      *user_model.User
		email, payload string
		signature      []byte
		committed      time.Time
	}
	verify := func(change func(*input)) *asymkey_model.CommitVerification {
		in := input{trust, committer, "user2@example.com", payload, signature, time.Now().Add(-time.Minute)}
		change(&in)
		defer test.MockVariableValue(&setting.Repository.Signing.TrustedX509, in.trust)()
		return parseCommitWithX509Signature(&git.Commit{
			ID:        git.Sha1ObjectFormat.EmptyObjectID(),
			Committer: &git.Signature{Email: in.email, When: in.committed},
			Signature: &git.CommitSignature{Signature: string(pem.EncodeToMemory(&pem.Block{Type: "SIGNED MESSAGE", Bytes: in.signature})), Payload: in.payload},
		}, in.committer)
	}

	t.Run("Verified", func(t *testing.T) {
		ret := verify(func(in *input) { in.email, in.committed = "USER2@example.com", time.Now().Add(-2*time.Hour) })
		require.True(t, ret.Verified, ret.Reason)
		assert.Equal(t, committer, ret.SigningUser)
		assert.Equal(t, committer, ret.CommittingUser)
		assert.Equal(t, "user2 / user2@example.com", ret.Reason)
		assert.Equal(t, "CN=test, O=Gitea", ret.SigningX509Cert.Issuer)
	})

	otherCA, _ := newTestX509Cert(t, nil, nil, 0)
	otherTrust := &setting.X509Trust{Roots: x509.NewCertPool()}
	otherTrust.Roots.AddCert(otherCA)
	crl, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1), RevokedCertificateEntries: []x509.RevocationListEntry{{SerialNumber: leaf.SerialNumber, RevocationTime: time.Now()}}}, ca, caKey)
	require.NoError(t, err)
	revokedTrust, err := setting.ParseX509Trust(append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crl})...))
	require.NoError(t, err)
	serverAuth, serverAuthKey := newTestX509Cert(t, ca, caKey, x509.KeyUsageDigitalSignature, x509.ExtKeyUsageServerAuth)
	keyAgreement, keyAgreementKey := newTestX509Cert(t, ca, caKey, x509.KeyUsageKeyAgreement, x509.ExtKeyUsageEmailProtection)
	attached, err := cms.Sign([]byte(payload), []*x509.Certificate{leaf}, leafKey)
	require.NoError(t, err)
	tampered := payload + "tampered"
	withSignature := func(der []byte) func(*input) {
		return func(in *input) { in.signature = der }
	}
	contentInfo, err := protocol.ParseContentInfo(signature)
	require.NoError(t, err)
	withSignedData := func(change func(*protocol.SignedData)) func(*input) {
		signedData, err := contentInfo.SignedDataContent()
		require.NoError(t, err)
		change(signedData)
		der, err := signedData.ContentInfoDER()
		require.NoError(t, err)
		return withSignature(der)
	}

	for name, tc := range map[string]struct {
		change  func(*input)
		reason  string
		warning bool
	}{
		"Disabled":           {func(in *input) { in.trust = nil }, asymkey_model.X509VerificationDisabled, false},
		"NoCommitterAccount": {func(in *input) { in.committer = &user_model.User{} }, "gpg.error.no_committer_account", false},
		"EmailMismatch":      {func(in *input) { in.email = "user2-other@example.com" }, asymkey_model.X509EmailMismatch, false},
		"UntrustedCA":        {func(in *input) { in.trust = otherTrust }, asymkey_model.X509UntrustedCertificate, false},
		"Revoked":            {func(in *input) { in.trust = revokedTrust }, asymkey_model.X509UntrustedCertificate, false},
		"SignedBeforeCommit": {func(in *input) { in.committed = time.Now().Add(time.Hour) }, asymkey_model.X509UntrustedCertificate, false},
		"ExtKeyUsage":        {withSignature(signTestX509(t, payload, serverAuth, serverAuthKey)), asymkey_model.X509UntrustedCertificate, false},
		"KeyUsage":           {withSignature(signTestX509(t, payload, keyAgreement, keyAgreementKey)), asymkey_model.X509UntrustedCertificate, false},
		"TamperedPayload":    {func(in *input) { in.payload = tampered }, asymkey_model.X509BadSignature, true},
		"TamperedDigest": {func(in *input) {
			digest, tamperedDigest := sha256.Sum256([]byte(payload)), sha256.Sum256([]byte(tampered))
			der := bytes.Replace(signature, digest[:], tamperedDigest[:], 1)
			require.NotEqual(t, signature, der)
			in.payload, in.signature = tampered, der
		}, asymkey_model.X509BadSignature, true},
		"Truncated":   {withSignature([]byte{0x30}), "gpg.error.extract_sign", false},
		"TooLarge":    {withSignature(append(signature, make([]byte, maxX509SignatureLength)...)), "gpg.error.extract_sign", false},
		"Attached":    {withSignature(attached), "gpg.error.extract_sign", false},
		"ContentType": {withSignedData(func(sd *protocol.SignedData) { sd.EncapContentInfo.EContentType = asn1.ObjectIdentifier{1, 2, 3} }), "gpg.error.extract_sign", false},
		"UnknownAlgorithm": {withSignedData(func(sd *protocol.SignedData) {
			sd.SignerInfos[0].SignatureAlgorithm.Algorithm = asn1.ObjectIdentifier{1, 2, 3}
		}), "gpg.error.extract_sign", false},
		"TooManyCertificates": {withSignedData(func(sd *protocol.SignedData) {
			sd.Certificates = slices.Repeat(sd.Certificates, maxX509SignatureCertificates+1)
		}), "gpg.error.extract_sign", false},
	} {
		ret := verify(tc.change)
		assert.False(t, ret.Verified, name)
		assert.Equal(t, tc.reason, ret.Reason, name)
		assert.Equal(t, tc.warning, ret.Warning, name)
	}
}

func newTestX509Cert(t *testing.T, parent *x509.Certificate, parentKey crypto.Signer, keyUsage x509.KeyUsage, extKeyUsage ...x509.ExtKeyUsage) (*x509.Certificate, crypto.Signer) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: keyUsage, ExtKeyUsage: extKeyUsage, EmailAddresses: []string{"user2@example.com"}}
	if parent == nil {
		template.Subject = pkix.Name{CommonName: "test", Organization: []string{"Gitea"}}
		template.IsCA, template.BasicConstraintsValid, template.KeyUsage = true, true, x509.KeyUsageCertSign|x509.KeyUsageCRLSign
		parent, parentKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), parentKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, key
}

func signTestX509(t *testing.T, payload string, cert *x509.Certificate, key crypto.Signer) []byte {
	der, err := cms.SignDetached([]byte(payload), []*x509.Certificate{cert}, key)
	require.NoError(t, err)
	return der
}
