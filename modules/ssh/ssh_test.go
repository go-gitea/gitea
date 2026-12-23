// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ssh

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/consts"
	"gitea.dev/modules/generate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
)

func TestGenKeyPair(t *testing.T) {
	testCases := []struct {
		keyType      generate.SSHKeyType
		expectedType any
	}{
		{
			keyType:      generate.SSHKeyRSA,
			expectedType: &rsa.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyED25519,
			expectedType: &ed25519.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyECDSA,
			expectedType: &ecdsa.PrivateKey{},
		},
		{
			keyType:      generate.SSHKeyMLDSA44Ed25519,
			expectedType: &gossh.CompositePrivateKey{},
		},
	}
	tmpDir := t.TempDir()
	for _, tc := range testCases {
		name := "gitea." + string(tc.keyType)
		fn := filepath.Join(tmpDir, name)
		t.Run("Generate "+name, func(t *testing.T) {
			require.NoError(t, GenKeyPair(fn, tc.keyType, 0))

			bytes, err := os.ReadFile(fn)
			require.NoError(t, err)

			privateKey, err := gossh.ParseRawPrivateKey(bytes)
			require.NoError(t, err)
			assert.IsType(t, tc.expectedType, privateKey)
		})
	}
	t.Run("Generate unknown key type", func(t *testing.T) {
		err := GenKeyPair(t.TempDir()+"gitea.badkey", "badkey", 0)
		require.Error(t, err)
	})
}

func TestInitKeys(t *testing.T) {
	tempDir := filepath.Join(t.TempDir(), "ssh")

	keyTypes := []string{"rsa", "ecdsa", "ed25519", "mldsa44-ed25519"}
	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")
		assert.NoFileExists(t, privKeyPath)
		assert.NoFileExists(t, pubKeyPath)
	}

	// Test basic creation
	keyFiles, err := InitDefaultHostKeys(tempDir)
	require.NoError(t, err)
	assert.Len(t, keyFiles, len(keyTypes))
	if !consts.IsWindows {
		info, err := os.Stat(tempDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	// Record file contents so regeneration can be detected
	content := map[string][]byte{}
	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")
		data, err := os.ReadFile(privKeyPath)
		require.NoError(t, err)
		content[privKeyPath] = data

		data, err = os.ReadFile(pubKeyPath)
		require.NoError(t, err)
		content[pubKeyPath] = data
	}

	// Test recreation on missing private key and noop for missing pub key
	require.NoError(t, os.Remove(filepath.Join(tempDir, "gitea.ecdsa.pub")))
	require.NoError(t, os.Remove(filepath.Join(tempDir, "gitea.ed25519")))

	keyFiles, err = InitDefaultHostKeys(tempDir)
	require.NoError(t, err)
	assert.Len(t, keyFiles, len(keyTypes))

	for _, keyType := range keyTypes {
		privKeyPath := filepath.Join(tempDir, "gitea."+keyType)
		pubKeyPath := filepath.Join(tempDir, "gitea."+keyType+".pub")

		dataPriv, err := os.ReadFile(privKeyPath)
		require.NoError(t, err)

		switch keyType {
		case "ecdsa":
			// ECDSA public key should be missing, private unchanged
			assert.Equal(t, content[privKeyPath], dataPriv)
			assert.NoFileExists(t, pubKeyPath)
		case "ed25519":
			// ed25519 private key was removed, so both keys regenerated
			dataPub, err := os.ReadFile(pubKeyPath)
			require.NoError(t, err)
			assert.NotEqual(t, content[privKeyPath], dataPriv)
			assert.NotEqual(t, content[pubKeyPath], dataPub)
		default:
			dataPub, err := os.ReadFile(pubKeyPath)
			require.NoError(t, err)
			assert.Equal(t, content[privKeyPath], dataPriv)
			assert.Equal(t, content[pubKeyPath], dataPub)
		}
	}

	require.NoError(t, createHostKeys([]string{filepath.Join(tempDir, "rsa"), filepath.Join(tempDir, "gitea.dsa")}))
	assert.NoFileExists(t, filepath.Join(tempDir, "rsa"))
	assert.NoFileExists(t, filepath.Join(tempDir, "gitea.dsa"))
}

func TestHostCertificates(t *testing.T) {
	newSigner := func(keyType generate.SSHKeyType) gossh.Signer {
		_, privateKeyPEM, err := generate.NewSSHKey(keyType, 0)
		require.NoError(t, err)
		signer, err := gossh.ParsePrivateKey(pem.EncodeToMemory(privateKeyPEM))
		require.NoError(t, err)
		return signer
	}
	writeFile := func(content []byte) string {
		file := filepath.Join(t.TempDir(), "key-cert.pub")
		require.NoError(t, os.WriteFile(file, content, 0o644))
		return file
	}
	ca := newSigner(generate.SSHKeyED25519)
	writeCert := func(certType uint32, signer gossh.Signer, modify ...func(cert *gossh.Certificate)) string {
		cert := &gossh.Certificate{Key: signer.PublicKey(), CertType: certType, ValidPrincipals: []string{"localhost"}, ValidBefore: gossh.CertTimeInfinity}
		require.NoError(t, cert.SignCert(rand.Reader, ca))
		for _, f := range modify {
			f(cert)
		}
		return writeFile(gossh.MarshalAuthorizedKey(cert))
	}
	shadowedSigner, ed25519Signer, rsaSigner := newSigner(generate.SSHKeyED25519), newSigner(generate.SSHKeyED25519), newSigner(generate.SSHKeyRSA)
	hostSigners := []gossh.Signer{shadowedSigner, ed25519Signer, rsaSigner} // only the last key of a type is offered
	hostCertFiles := []string{writeCert(gossh.HostCert, rsaSigner), writeCert(gossh.HostCert, ed25519Signer)}

	for _, tc := range []struct{ certFile, expectedErr string }{
		{writeFile([]byte("invalid")), "no key found"},
		{writeFile(gossh.MarshalAuthorizedKey(rsaSigner.PublicKey())), "is not a host certificate"},
		{writeCert(gossh.UserCert, rsaSigner), "is not a host certificate"},
		{writeCert(gossh.HostCert, ed25519Signer, func(cert *gossh.Certificate) { cert.Serial++ }), "certificate signature does not verify"},
		{writeCert(gossh.HostCert, ed25519Signer, func(cert *gossh.Certificate) { cert.ValidPrincipals = nil }), "empty principal"},
		{writeCert(gossh.HostCert, newSigner(generate.SSHKeyECDSA)), "must belong to the last ecdsa-sha2-nistp256 key"},
		{writeCert(gossh.HostCert, shadowedSigner), "must belong to the last ssh-ed25519 key"},
		{writeCert(gossh.HostCert, rsaSigner), "there is already another ssh-rsa-cert-v01@openssh.com"},
	} {
		_, err := loadHostCertificates(append(hostCertFiles[:1:1], tc.certFile), hostSigners)
		assert.ErrorContains(t, err, tc.certFile)
		assert.ErrorContains(t, err, tc.expectedErr)
	}

	_, err := loadHostCertificates([]string{writeCert(gossh.HostCert, ed25519Signer, func(cert *gossh.Certificate) {
		cert.ValidBefore = 1
		require.NoError(t, cert.SignCert(rand.Reader, ca))
	})}, hostSigners)
	require.NoError(t, err, "only clients check the validity period")

	hostCertSigners, err := loadHostCertificates(hostCertFiles, hostSigners)
	require.NoError(t, err)
	srv := &sshServer{hostSigners: hostSigners, hostCertSigners: hostCertSigners}
	config := srv.newServerConfig(t.Context())
	config.NoClientAuth = true

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		for {
			netConn, err := listener.Accept()
			if err != nil {
				return
			}
			if conn, _, reqs, err := gossh.NewServerConn(netConn, config); err == nil {
				srv.announceHostKeys(conn)
				go srv.handleGlobalRequests(conn, reqs)
			}
		}
	}()

	var announcedKeys []byte
	for _, signer := range hostSigners {
		announcedKeys = append(announcedKeys, gossh.Marshal(struct{ Key []byte }{signer.PublicKey().Marshal()})...)
	}
	certChecker := &gossh.CertChecker{IsHostAuthority: func(auth gossh.PublicKey, _ string) bool {
		return bytes.Equal(auth.Marshal(), ca.PublicKey().Marshal())
	}}
	for _, tc := range []struct {
		hostKeyAlgo     string
		hostKeyCallback gossh.HostKeyCallback
		rsaProofAlgo    string
	}{
		{gossh.CertAlgoED25519v01, certChecker.CheckHostKey, gossh.KeyAlgoRSASHA512},
		{gossh.KeyAlgoED25519, gossh.FixedHostKey(ed25519Signer.PublicKey()), gossh.KeyAlgoRSASHA512},
		{gossh.CertAlgoRSASHA256v01, certChecker.CheckHostKey, gossh.KeyAlgoRSASHA256},
	} {
		netConn, err := net.Dial("tcp", listener.Addr().String())
		require.NoError(t, err)
		defer netConn.Close()
		conn, _, reqs, err := gossh.NewClientConn(netConn, "localhost:22", &gossh.ClientConfig{HostKeyAlgorithms: []string{tc.hostKeyAlgo}, HostKeyCallback: tc.hostKeyCallback})
		require.NoError(t, err)
		announcement := <-reqs
		assert.Equal(t, announcedKeys, announcement.Payload, "certificates must not be announced")

		ok, proof, err := conn.SendRequest("hostkeys-prove-00@openssh.com", true, gossh.Marshal(struct{ Key []byte }{rsaSigner.PublicKey().Marshal()}))
		require.NoError(t, err)
		require.True(t, ok)
		var signature struct{ Blob []byte }
		require.NoError(t, gossh.Unmarshal(proof, &signature))
		var rsaSignature gossh.Signature
		require.NoError(t, gossh.Unmarshal(signature.Blob, &rsaSignature))
		assert.Equal(t, tc.rsaProofAlgo, rsaSignature.Format, "OpenSSH only accepts the negotiated RSA hash, %s", tc.hostKeyAlgo)
	}
}
