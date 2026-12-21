// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
)

// Scheme describes protocol types
type Scheme string

// enumerates all the scheme types
const (
	HTTP     Scheme = "http"
	HTTPS    Scheme = "https"
	FCGI     Scheme = "fcgi"
	FCGIUnix Scheme = "fcgi+unix"
	HTTPUnix Scheme = "http+unix"
)

// LandingPage describes the default page
type LandingPage string

// enumerates all the landing page types
const (
	LandingPageHome          LandingPage = "/"
	LandingPageExplore       LandingPage = "/explore"
	LandingPageOrganizations LandingPage = "/explore/organizations"
	LandingPageLogin         LandingPage = "/user/login"
)

const (
	PublicURLAuto   = "auto"
	PublicURLLegacy = "legacy"
	PublicURLNever  = "never"
)

// Server settings
var (
	// AppURL is the Application ROOT_URL. It always has a '/' suffix
	// It maps to ini:"ROOT_URL"
	AppURL    string
	AppDomain string

	// PublicURLDetection controls how to use the HTTP request headers to detect public URL
	PublicURLDetection string

	// AppSubURL represents the sub-url mounting point for gitea, parsed from "ROOT_URL"
	// It is either "" or starts with '/' and ends without '/', such as '/{sub-path}'.
	// This value is empty if site does not have sub-url.
	AppSubURL string

	// UseSubURLPath makes Gitea handle requests with sub-path like "/sub-path/owner/repo/...",
	// to make it easier to debug sub-path related problems without a reverse proxy.
	UseSubURLPath bool

	// AppDataPath is the default path for storing data.
	// It maps to ini:"APP_DATA_PATH" in [server] and defaults to AppWorkPath + "/data"
	AppDataPath string

	// LocalURL is the url for locally running applications to contact Gitea. It always has a '/' suffix
	// It maps to ini:"LOCAL_ROOT_URL" in [server]
	LocalURL string

	// appTempPathInternal is the temporary path for the app, it is only an internal variable
	// DO NOT use it directly, always use AppDataTempDir
	appTempPathInternal string

	Protocol                   Scheme
	UseProxyProtocol           bool
	ProxyProtocolTLSBridging   bool
	ProxyProtocolHeaderTimeout time.Duration
	ProxyProtocolAcceptUnknown bool
	HTTPAddr                   string
	HTTPPort                   string
	LocalUseProxyProtocol      bool
	RedirectOtherPort          bool
	RedirectorUseProxyProtocol bool
	PortToRedirect             string
	CertFile                   string
	KeyFile                    string
	StaticRootPath             string
	StaticCacheTime            time.Duration
	EnableGzip                 bool
	LandingPageURL             LandingPage
	UnixSocketPermission       uint32
	EnablePprof                bool
	PprofDataPath              string
	EnableAcme                 bool
	AcmeTOS                    bool
	AcmeLiveDirectory          string
	AcmeEmail                  string
	AcmeURL                    string
	AcmeProfile                string
	AcmeEABKID                 string
	AcmeEABHMAC                string
	AcmeCARoot                 string
	SSLMinimumVersion          string
	SSLMaximumVersion          string
	SSLCurvePreferences        []string
	SSLCipherSuites            []string
	GracefulRestartable        bool
	GracefulHammerTime         time.Duration
	StartupTimeout             time.Duration
	PerWriteTimeout            = 30 * time.Second
	PerWritePerKbTimeout       = 10 * time.Second
	StaticURLPrefix            string // no trailing slash, defaults to AppSubURL, the URL can be relative or absolute
)

type serverOptions struct {
	Protocol           string
	HTTPAddr           string `ini:"HTTP_ADDR"`
	HTTPPort           string `ini:"HTTP_PORT"`
	RootURL            string `ini:"ROOT_URL"`
	PublicURLDetection string `ini:"PUBLIC_URL_DETECTION"`
	UseSubURLPath      bool   `ini:"USE_SUB_URL_PATH"`
	StaticURLPrefix    string `ini:"STATIC_URL_PREFIX"`
	LocalRootURL       string `ini:"LOCAL_ROOT_URL"`

	UseProxyProtocol           bool
	ProxyProtocolTLSBridging   bool          `ini:"PROXY_PROTOCOL_TLS_BRIDGING"`
	ProxyProtocolHeaderTimeout time.Duration `zero:"allowed"`
	ProxyProtocolAcceptUnknown bool
	LocalUseProxyProtocol      optional.Option[bool]
	RedirectOtherPort          bool
	RedirectorUseProxyProtocol optional.Option[bool]
	PortToRedirect             string
	UnixSocketPermission       string

	CertFile            string
	KeyFile             string
	SSLMinVersion       string   `ini:"SSL_MIN_VERSION"`
	SSLMaxVersion       string   `ini:"SSL_MAX_VERSION"`
	SSLCurvePreferences []string `ini:"SSL_CURVE_PREFERENCES"`
	SSLCipherSuites     []string `ini:"SSL_CIPHER_SUITES"`

	EnableAcme    bool
	AcmeURL       string `ini:"ACME_URL"`
	AcmeProfile   string
	AcmeEABKID    string `ini:"ACME_EAB_KID"`
	AcmeCARoot    string `ini:"ACME_CA_ROOT"`
	AcmeAcceptTOS bool   `ini:"ACME_ACCEPTTOS"`
	AcmeDirectory string
	AcmeEmail     string

	AllowGracefulRestarts bool
	GracefulHammerTime    time.Duration `zero:"allowed"`
	StartupTimeout        time.Duration `zero:"allowed"`
	PerWriteTimeout       time.Duration `zero:"allowed"`
	PerWritePerKbTimeout  time.Duration `zero:"allowed"`

	StaticRootPath  string
	StaticCacheTime time.Duration `zero:"allowed"`
	AppDataPath     string
	AppTempPath     string
	EnableGzip      bool
	EnablePprof     bool
	PprofDataPath   string
	LandingPage     string
}

func loadServerOptions(rootCfg ConfigProvider) serverOptions {
	opts := serverOptions{
		Protocol:                   "http",
		HTTPAddr:                   "0.0.0.0",
		HTTPPort:                   "3000",
		PublicURLDetection:         PublicURLAuto,
		ProxyProtocolHeaderTimeout: 5 * time.Second,
		PortToRedirect:             "80",
		UnixSocketPermission:       "666",
		AcmeDirectory:              "https",
		AllowGracefulRestarts:      true,
		GracefulHammerTime:         60 * time.Second,
		PerWriteTimeout:            30 * time.Second,
		PerWritePerKbTimeout:       10 * time.Second,
		StaticRootPath:             util.IfZero(StaticRootPath, AppWorkPath),
		StaticCacheTime:            6 * time.Hour,
		AppDataPath:                filepath.Join(AppWorkPath, "data"),
		PprofDataPath:              filepath.Join(AppWorkPath, "data/tmp/pprof"),
		LandingPage:                "home",
	}
	mustMapSetting(rootCfg, "server", &opts)
	declareOptions(rootCfg.Section("server"), "DOMAIN", "ACME_EAB_HMAC", "ACME_EAB_HMAC_URI") // DOMAIN is only used by references in other options
	return opts
}

func loadServerDomainAndURL(opts *serverOptions, protocol string) {
	AppURL = util.IfZero(opts.RootURL, protocol+"://localhost:"+HTTPPort)
	PublicURLDetection = opts.PublicURLDetection
	if PublicURLDetection != PublicURLAuto && PublicURLDetection != PublicURLLegacy && PublicURLDetection != PublicURLNever {
		log.Fatal("Invalid PUBLIC_URL_DETECTION value: %s", PublicURLDetection)
	}

	// Check validity of AppURL
	appURL, err := url.Parse(AppURL)
	if err != nil {
		log.Fatal("Invalid ROOT_URL %q: %s", AppURL, err)
	}
	// Remove default ports from AppURL.
	// (scheme-based URL normalization, RFC 3986 section 6.2.3)
	if (appURL.Scheme == string(HTTP) && appURL.Port() == "80") || (appURL.Scheme == string(HTTPS) && appURL.Port() == "443") {
		appURL.Host = appURL.Hostname()
	}
	// This should be TrimRight to ensure that there is only a single '/' at the end of AppURL.
	AppURL = strings.TrimRight(appURL.String(), "/") + "/"

	// AppSubURL should start with '/' and end without '/', such as '/{subpath}'.
	// This value is empty if site does not have sub-url.
	AppSubURL = strings.TrimSuffix(appURL.Path, "/")
	UseSubURLPath = opts.UseSubURLPath
	StaticURLPrefix = strings.TrimSuffix(util.IfZero(opts.StaticURLPrefix, AppSubURL), "/")
	AppDomain = appURL.Hostname()
}

func loadServerFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("server")
	AppName = rootCfg.Section("").Key("APP_NAME").MustString("Gitea: Git with a cup of tea")

	opts := loadServerOptions(rootCfg)
	HTTPAddr = opts.HTTPAddr
	HTTPPort = opts.HTTPPort
	EnableAcme = opts.EnableAcme
	if opts.Protocol != "https" && EnableAcme {
		log.Fatal("ACME could only be used with HTTPS protocol")
	}

	switch opts.Protocol {
	case "http":
		Protocol = HTTP
	case "https":
		Protocol = HTTPS
		if EnableAcme {
			AcmeURL = opts.AcmeURL
			AcmeProfile = opts.AcmeProfile
			AcmeEABKID = opts.AcmeEABKID
			AcmeEABHMAC = strings.TrimRight(loadSecret(sec, "ACME_EAB_HMAC_URI", "ACME_EAB_HMAC"), "=")
			if (AcmeEABKID == "") != (AcmeEABHMAC == "") {
				log.Fatal("ACME_EAB_KID and ACME_EAB_HMAC (or ACME_EAB_HMAC_URI) must be set together")
			}
			AcmeCARoot = opts.AcmeCARoot

			AcmeTOS = opts.AcmeAcceptTOS
			if !AcmeTOS {
				log.Fatal("ACME TOS is not accepted (ACME_ACCEPTTOS).")
			}
			AcmeLiveDirectory = opts.AcmeDirectory
			AcmeEmail = opts.AcmeEmail
		} else {
			CertFile = opts.CertFile
			KeyFile = opts.KeyFile
			if len(CertFile) > 0 && !filepath.IsAbs(CertFile) {
				CertFile = filepath.Join(CustomPath, CertFile)
			}
			if len(KeyFile) > 0 && !filepath.IsAbs(KeyFile) {
				KeyFile = filepath.Join(CustomPath, KeyFile)
			}
		}
		SSLMinimumVersion = opts.SSLMinVersion
		SSLMaximumVersion = opts.SSLMaxVersion
		SSLCurvePreferences = opts.SSLCurvePreferences
		SSLCipherSuites = opts.SSLCipherSuites
	case "fcgi":
		Protocol = FCGI
	case "fcgi+unix", "unix", "http+unix":
		switch opts.Protocol {
		case "fcgi+unix":
			Protocol = FCGIUnix
		case "unix":
			LogStartupProblem(1, log.WARN, "unix PROTOCOL value is deprecated, please use http+unix")
			fallthrough
		default: // "http+unix"
			Protocol = HTTPUnix
		}
		permission, err := strconv.ParseUint(opts.UnixSocketPermission, 8, 32)
		if err != nil || permission > 0o777 {
			log.Fatal("Failed to parse unixSocketPermission: %s", opts.UnixSocketPermission)
		}

		UnixSocketPermission = uint32(permission)
		if !filepath.IsAbs(HTTPAddr) {
			HTTPAddr = filepath.Join(AppWorkPath, HTTPAddr)
		}
	default:
		log.Fatal("Invalid PROTOCOL %q", opts.Protocol)
	}
	UseProxyProtocol = opts.UseProxyProtocol
	ProxyProtocolTLSBridging = opts.ProxyProtocolTLSBridging
	ProxyProtocolHeaderTimeout = opts.ProxyProtocolHeaderTimeout
	ProxyProtocolAcceptUnknown = opts.ProxyProtocolAcceptUnknown
	GracefulRestartable = opts.AllowGracefulRestarts
	GracefulHammerTime = opts.GracefulHammerTime
	StartupTimeout = opts.StartupTimeout
	PerWriteTimeout = opts.PerWriteTimeout
	PerWritePerKbTimeout = opts.PerWritePerKbTimeout

	loadServerDomainAndURL(&opts, string(Protocol))

	var defaultLocalURL string
	switch Protocol {
	case HTTPUnix:
		defaultLocalURL = "http://unix/"
	case FCGI:
		defaultLocalURL = AppURL
	case FCGIUnix:
		defaultLocalURL = AppURL
	case HTTP, HTTPS:
		defaultLocalURL = string(Protocol) + "://"
		if HTTPAddr == "0.0.0.0" {
			defaultLocalURL += net.JoinHostPort("localhost", HTTPPort) + "/"
		} else {
			defaultLocalURL += net.JoinHostPort(HTTPAddr, HTTPPort) + "/"
		}
	default:
		log.Fatal("Invalid PROTOCOL %q", Protocol)
	}
	LocalURL = util.IfZero(opts.LocalRootURL, defaultLocalURL)
	LocalURL = strings.TrimRight(LocalURL, "/") + "/"
	LocalUseProxyProtocol = opts.LocalUseProxyProtocol.ValueOrDefault(UseProxyProtocol)
	RedirectOtherPort = opts.RedirectOtherPort
	PortToRedirect = opts.PortToRedirect
	RedirectorUseProxyProtocol = opts.RedirectorUseProxyProtocol.ValueOrDefault(UseProxyProtocol)
	StaticRootPath = opts.StaticRootPath
	StaticCacheTime = opts.StaticCacheTime
	AppDataPath = opts.AppDataPath
	if !filepath.IsAbs(AppDataPath) {
		AppDataPath = filepath.ToSlash(filepath.Join(AppWorkPath, AppDataPath))
	}
	if IsInTesting && HasInstallLock(rootCfg) {
		// FIXME: in testing, the "app data" directory is not correctly initialized before loading settings
		if _, err := os.Stat(AppDataPath); err != nil {
			_ = os.MkdirAll(AppDataPath, os.ModePerm)
		}
	}

	appTempPathInternal = opts.AppTempPath
	if appTempPathInternal != "" {
		if !filepath.IsAbs(appTempPathInternal) {
			appTempPathInternal = filepath.Join(AppDataPath, appTempPathInternal)
		}
		if _, err := os.Stat(appTempPathInternal); err != nil {
			log.Fatal("APP_TEMP_PATH %q is not accessible: %v", appTempPathInternal, err)
		}
		appTempPathInternal, _ = filepath.Abs(appTempPathInternal)
	}

	// HINT: GOLANG-HTTP-TMPDIR: Some Golang packages (like "http") use os.TempDir() to create temporary files when uploading files.
	// So ideally we should set the TMPDIR environment variable to make them use our managed temp directory.
	// But there is no clear place to set it currently, for example: when running "install" page, the AppDataPath is not ready yet, then AppDataTempDir won't work

	EnableGzip = opts.EnableGzip
	EnablePprof = opts.EnablePprof
	PprofDataPath = opts.PprofDataPath
	if !filepath.IsAbs(PprofDataPath) {
		PprofDataPath = filepath.Join(AppWorkPath, PprofDataPath)
	}
	checkOverlappedPath("[server].PPROF_DATA_PATH", PprofDataPath)

	switch opts.LandingPage {
	case "explore":
		LandingPageURL = LandingPageExplore
	case "organizations":
		LandingPageURL = LandingPageOrganizations
	case "login":
		LandingPageURL = LandingPageLogin
	case "home":
		LandingPageURL = LandingPageHome
	default:
		LandingPageURL = LandingPage(opts.LandingPage)
	}
}
