// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/caddyserver/certmagic"
	"github.com/mholt/acmez/v3/acme"
)

func getCARoot(path string) (*x509.CertPool, error) {
	r, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(r)
	if block == nil {
		return nil, fmt.Errorf("no PEM found in the file %s", path)
	}
	caRoot, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	certPool := x509.NewCertPool()
	certPool.AddCert(caRoot)
	return certPool, nil
}

// newACMEConfig builds the certmagic config and ACME issuer from the settings.
// It also replaces certmagic's global defaults, see the FIXME below.
func newACMEConfig(enableHTTPChallenge, enableTLSALPNChallenge bool, altHTTPPort, altTLSALPNPort int) (*certmagic.Config, *certmagic.ACMEIssuer) {
	// Try to use private CA root if provided, otherwise defaults to system's trust
	var certPool *x509.CertPool
	if setting.AcmeCARoot != "" {
		var err error
		certPool, err = getCARoot(setting.AcmeCARoot)
		if err != nil {
			log.Warn("Failed to parse CA Root certificate, using default CA trust: %v", err)
		}
	}
	var externalAccount *acme.EAB
	if setting.AcmeEABHMAC != "" {
		externalAccount = &acme.EAB{KeyID: setting.AcmeEABKID, MACKey: setting.AcmeEABHMAC}
	}
	// FIXME: this path is not right, it uses "AppWorkPath" incorrectly, and writes the data into "AppWorkPath/https"
	// Ideally it should migrate to AppDataPath write to "AppDataPath/https"
	// And one more thing, no idea why we should set the global default variables here
	// But it seems that the current ACME code needs these global variables to make renew work.
	// Otherwise, "renew" will use incorrect storage path
	oldDefaultACME := certmagic.DefaultACME
	certmagic.Default.Storage = &certmagic.FileStorage{Path: setting.AcmeLiveDirectory}
	certmagic.DefaultACME = certmagic.ACMEIssuer{
		// Try to use the default values provided by DefaultACME.
		CA: util.IfZero(setting.AcmeURL, oldDefaultACME.CA),
		// A custom CA must not retry against Let's Encrypt staging.
		TestCA:    util.Iif(setting.AcmeURL == "", oldDefaultACME.TestCA, ""),
		Logger:    oldDefaultACME.Logger,
		HTTPProxy: oldDefaultACME.HTTPProxy,

		TrustedRoots:            certPool,
		Email:                   setting.AcmeEmail,
		Agreed:                  setting.AcmeTOS,
		Profile:                 setting.AcmeProfile,
		ExternalAccount:         externalAccount,
		DisableHTTPChallenge:    !enableHTTPChallenge,
		DisableTLSALPNChallenge: !enableTLSALPNChallenge,
		ListenHost:              setting.HTTPAddr,
		AltTLSALPNPort:          altTLSALPNPort,
		AltHTTPPort:             altHTTPPort,
	}

	magic := certmagic.NewDefault()
	myACME := certmagic.NewACMEIssuer(magic, certmagic.DefaultACME)
	magic.Issuers = []certmagic.Issuer{myACME}
	return magic, myACME
}

func runACME(listenAddr string, m http.Handler) error {
	// If HTTP Challenge enabled, needs to be serving on port 80. For TLSALPN needs 443.
	// Due to docker port mapping this can't be checked programmatically
	// TODO: these are placeholders until we add options for each in settings with appropriate warning
	enableHTTPChallenge := true
	enableTLSALPNChallenge := true
	altHTTPPort := 0
	altTLSALPNPort := 0

	if p, err := strconv.Atoi(setting.PortToRedirect); err == nil {
		altHTTPPort = p
	}
	if p, err := strconv.Atoi(setting.HTTPPort); err == nil {
		altTLSALPNPort = p
	}

	magic, myACME := newACMEConfig(enableHTTPChallenge, enableTLSALPNChallenge, altHTTPPort, altTLSALPNPort)

	// Obtain certificates or renew them if necessary. ManageSync fails closed on
	// renewal errors even when a still-valid certificate is already on disk, which
	// takes HTTPS down on restart (https://github.com/go-gitea/gitea/issues/38519).
	// Prefer keeping the existing cert and retrying renewals asynchronously.
	ctx := graceful.GetManager().ShutdownContext()
	err := magic.ManageSync(ctx, []string{setting.AppDomain})
	if err != nil {
		cert, cacheErr := magic.CacheManagedCertificate(ctx, setting.AppDomain)
		if cacheErr != nil || cert.Expired() {
			return errors.Join(err, cacheErr)
		}
		log.Error("ACME certificate manage failed; continuing with existing certificate: %v", err)
		if err := magic.ManageAsync(ctx, []string{setting.AppDomain}); err != nil {
			log.Error("Failed to start async ACME management: %v", err)
		}
	}

	// certmagic only advertises its own ACME challenge protocol, applyTLSSettings appends ours
	tlsConfig := applyTLSSettings(magic.TLSConfig())

	if enableHTTPChallenge {
		go func() {
			_, _, finished := process.GetManager().AddTypedContext(graceful.GetManager().HammerContext(), "Web: ACME HTTP challenge server", process.SystemProcessType, true)
			defer finished()

			log.Info("Running Let's Encrypt handler on %s", setting.HTTPAddr+":"+setting.PortToRedirect)
			// all traffic coming into HTTP will be redirected to HTTPS automatically (LE HTTP-01 validation happens here)
			err := runHTTP("tcp", net.JoinHostPort(setting.HTTPAddr, setting.PortToRedirect), "Let's Encrypt HTTP Challenge", myACME.HTTPChallengeHandler(http.HandlerFunc(runLetsEncryptFallbackHandler)), setting.RedirectorUseProxyProtocol)
			if err != nil {
				log.Fatal("Failed to start the Let's Encrypt handler on port %s: %v", setting.PortToRedirect, err)
			}
		}()
	}

	return runHTTPSWithTLSConfig("tcp", listenAddr, "Web", tlsConfig, m, setting.UseProxyProtocol, setting.ProxyProtocolTLSBridging)
}

func runLetsEncryptFallbackHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Use HTTPS", http.StatusBadRequest)
		return
	}
	// Remove the trailing slash at the end of setting.AppURL, the request
	// URI always contains a leading slash, which would result in a double
	// slash
	target := strings.TrimSuffix(setting.AppURL, "/") + r.URL.RequestURI()
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
}
