// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2_provider

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/golang-jwt/jwt/v5"
)

// ErrInvalidAlgorithmType represents an invalid algorithm error.
type ErrInvalidAlgorithmType struct {
	Algorithm string
}

func (err ErrInvalidAlgorithmType) Error() string {
	return "JWT signing algorithm is not supported: " + err.Algorithm
}

// JWTSigningKey represents a algorithm/key pair to sign JWTs
type JWTSigningKey interface {
	IsSymmetric() bool
	SigningMethod() jwt.SigningMethod
	SignKey() any
	VerifyKey() any
	ToJWK() (map[string]string, error)
	PreProcessToken(*jwt.Token)
}

type hmacSigningKey struct {
	signingMethod jwt.SigningMethod
	secret        []byte
}

func (key hmacSigningKey) IsSymmetric() bool {
	return true
}

func (key hmacSigningKey) SigningMethod() jwt.SigningMethod {
	return key.signingMethod
}

func (key hmacSigningKey) SignKey() any {
	return key.secret
}

func (key hmacSigningKey) VerifyKey() any {
	return key.secret
}

func (key hmacSigningKey) ToJWK() (map[string]string, error) {
	return map[string]string{
		"kty": "oct",
		"alg": key.SigningMethod().Alg(),
	}, nil
}

func (key hmacSigningKey) PreProcessToken(*jwt.Token) {}

type asymmetricSigningKey struct {
	signingMethod jwt.SigningMethod
	key           crypto.Signer
	id            string
}

func newAsymmetricSigningKey(signingMethod jwt.SigningMethod, key crypto.Signer) (asymmetricSigningKey, error) {
	kid, err := util.CreatePublicKeyFingerprint(key.Public())
	if err != nil {
		return asymmetricSigningKey{}, err
	}

	return asymmetricSigningKey{
		signingMethod: signingMethod,
		key:           key,
		id:            base64.RawURLEncoding.EncodeToString(kid),
	}, nil
}

func (key asymmetricSigningKey) IsSymmetric() bool {
	return false
}

func (key asymmetricSigningKey) SigningMethod() jwt.SigningMethod {
	return key.signingMethod
}

func (key asymmetricSigningKey) SignKey() any {
	return key.key
}

func (key asymmetricSigningKey) VerifyKey() any {
	return key.key.Public()
}

func (key asymmetricSigningKey) PreProcessToken(token *jwt.Token) {
	token.Header["kid"] = key.id
}

func (key asymmetricSigningKey) ToJWK() (map[string]string, error) {
	switch privKey := key.key.(type) {
	case *rsa.PrivateKey:
		pubKey := &privKey.PublicKey
		return map[string]string{
			"kty": "RSA",
			"alg": key.SigningMethod().Alg(),
			"kid": key.id,
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pubKey.E)).Bytes()),
			"n":   base64.RawURLEncoding.EncodeToString(pubKey.N.Bytes()),
		}, nil
	case ed25519.PrivateKey:
		pubKey := privKey.Public().(ed25519.PublicKey) //nolint:forcetypeassert // ed25519.PrivateKey.Public always returns ed25519.PublicKey
		return map[string]string{
			"alg": key.SigningMethod().Alg(),
			"kid": key.id,
			"kty": "OKP",
			"crv": "Ed25519",
			"x":   base64.RawURLEncoding.EncodeToString(pubKey),
		}, nil
	case *ecdsa.PrivateKey:
		pubKey := &privKey.PublicKey
		// PublicKey.Bytes returns the uncompressed SEC 1 format: 0x04 || X || Y
		pubKeyBytes, err := pubKey.Bytes()
		if err != nil {
			return nil, err
		}
		coordLen := (len(pubKeyBytes) - 1) / 2
		return map[string]string{
			"kty": "EC",
			"alg": key.SigningMethod().Alg(),
			"kid": key.id,
			"crv": pubKey.Params().Name,
			"x":   base64.RawURLEncoding.EncodeToString(pubKeyBytes[1 : 1+coordLen]),
			"y":   base64.RawURLEncoding.EncodeToString(pubKeyBytes[1+coordLen:]),
		}, nil
	default:
		return nil, jwt.ErrInvalidKeyType
	}
}

var supportedJWTSigningMethods = map[string]jwt.SigningMethod{
	"HS256": jwt.SigningMethodHS256,
	"HS384": jwt.SigningMethodHS384,
	"HS512": jwt.SigningMethodHS512,
	"RS256": jwt.SigningMethodRS256,
	"RS384": jwt.SigningMethodRS384,
	"RS512": jwt.SigningMethodRS512,
	"ES256": jwt.SigningMethodES256,
	"ES384": jwt.SigningMethodES384,
	"ES512": jwt.SigningMethodES512,
	"EdDSA": jwt.SigningMethodEdDSA,
}

// CreateJWTSigningKey creates a signing key from an algorithm / key pair.
func CreateJWTSigningKey(algorithm string, key any) (JWTSigningKey, error) {
	signingMethod, ok := supportedJWTSigningMethods[algorithm]
	if !ok {
		return nil, ErrInvalidAlgorithmType{algorithm}
	}

	switch signingMethod.(type) {
	case *jwt.SigningMethodEd25519:
		privateKey, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, jwt.ErrInvalidKeyType
		}
		return newAsymmetricSigningKey(signingMethod, privateKey)
	case *jwt.SigningMethodECDSA:
		privateKey, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return nil, jwt.ErrInvalidKeyType
		}
		return newAsymmetricSigningKey(signingMethod, privateKey)
	case *jwt.SigningMethodRSA:
		privateKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, jwt.ErrInvalidKeyType
		}
		return newAsymmetricSigningKey(signingMethod, privateKey)
	default:
		secret, ok := key.([]byte)
		if !ok {
			return nil, jwt.ErrInvalidKeyType
		}
		return hmacSigningKey{signingMethod, secret}, nil
	}
}

// DefaultSigningKey is the default signing key for JWTs.
var DefaultSigningKey JWTSigningKey

// InitSigningKey creates the default signing key from settings or creates a random key.
func InitSigningKey() error {
	algorithm := setting.OAuth2.JWTSigningAlgorithm
	signingMethod, ok := supportedJWTSigningMethods[algorithm]
	if !ok {
		return ErrInvalidAlgorithmType{algorithm}
	}

	var (
		err error
		key any
	)
	if _, isHMAC := signingMethod.(*jwt.SigningMethodHMAC); isHMAC {
		key = setting.GetGeneralTokenSigningSecret()
	} else {
		key, err = LoadOrCreateAsymmetricKey(setting.OAuth2.JWTSigningPrivateKeyFile, algorithm)
	}
	if err != nil {
		return fmt.Errorf("Error while loading or creating JWT key: %w", err)
	}

	signingKey, err := CreateJWTSigningKey(algorithm, key)
	if err != nil {
		return err
	}

	DefaultSigningKey = signingKey

	return nil
}

func LoadOrCreateAsymmetricKey(keyPath, algorithm string) (any, error) {
	isExist, err := util.IsExist(keyPath)
	if err != nil {
		return nil, fmt.Errorf("unable to check if %s exists: %w", keyPath, err)
	}
	if !isExist {
		err := func() error {
			key, err := func() (any, error) {
				switch {
				case strings.HasPrefix(algorithm, "RS"):
					return rsa.GenerateKey(rand.Reader, 4096)
				case algorithm == "EdDSA":
					_, pk, err := ed25519.GenerateKey(rand.Reader)
					return pk, err
				case algorithm == "ES384":
					return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
				case algorithm == "ES512":
					return ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
				default:
					return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
				}
			}()
			if err != nil {
				return err
			}

			bytes, err := x509.MarshalPKCS8PrivateKey(key)
			if err != nil {
				return err
			}

			privateKeyPEM := &pem.Block{Type: "PRIVATE KEY", Bytes: bytes}

			if err := os.MkdirAll(filepath.Dir(keyPath), os.ModePerm); err != nil {
				return err
			}

			f, err := os.CreateTemp(filepath.Dir(keyPath), filepath.Base(keyPath)+".*.tmp")
			if err != nil {
				return err
			}
			defer func() { _ = util.RemoveWithRetry(f.Name()) }()
			if err := errors.Join(pem.Encode(f, privateKeyPEM), f.Close()); err != nil {
				return err
			}
			// publish complete keys only, without replacing one another instance sharing the data path created first
			if err := os.Link(f.Name(), keyPath); err != nil && !errors.Is(err, fs.ErrExist) {
				return util.RenameWithRetry(f.Name(), keyPath) // filesystems without hard links
			}
			return nil
		}()
		if err != nil {
			return nil, fmt.Errorf("error generating private key: %w", err)
		}
	}

	bytes, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}

	block, _ := pem.Decode(bytes)
	if block == nil {
		return nil, fmt.Errorf("no valid PEM data found in %s", keyPath)
	} else if block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("expected PRIVATE KEY, got %s in %s", block.Type, keyPath)
	}

	return x509.ParsePKCS8PrivateKey(block.Bytes)
}
