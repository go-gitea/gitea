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
	// The protocol the server listens on. One of "http", "https", "http+unix", "fcgi" or "fcgi+unix".
	Protocol string

	// The AppURL is used to generate public URL links, defaults to "{PROTOCOL}://localhost:{HTTP_PORT}/".
	// Most users should set it to the real website URL of their Gitea instance when there is a reverse proxy.
	RootURL string `ini:"ROOT_URL"`

	// Controls how to detect the public URL. Most instances should use the "auto" behavior,
	// especially when the Gitea instance needs to be accessed in a container network.
	// * legacy: (default <= 1.25) detect the public URL from "Host" header if "X-Forwarded-Proto" header exists, otherwise use "ROOT_URL".
	// * auto: (default >= 1.26) always use "Host" header, and also use "X-Forwarded-Proto" header if it exists. If no "Host" header, use "ROOT_URL".
	// * never: always use "ROOT_URL", never detect from request headers.
	PublicURLDetection string

	// For development purpose only. It makes Gitea handle sub-path ("/sub-path/owner/repo/...") directly when debugging without a reverse proxy.
	// DO NOT USE IT IN PRODUCTION!!!
	UseSubURLPath bool

	// when STATIC_URL_PREFIX is empty it will follow ROOT_URL
	StaticURLPrefix string

	// The address to listen on. Either a IPv4/IPv6 address or the path to a unix socket.
	// If PROTOCOL is set to "http+unix" or "fcgi+unix", this should be the name of the Unix socket file to use.
	// Relative paths will be made absolute against the _`AppWorkPath`_.
	HTTPAddr string

	// The port to listen on for "http" or "https" protocol. Leave empty when using a unix socket.
	HTTPPort string

	// Expect PROXY protocol headers on connections
	UseProxyProtocol bool

	// Use PROXY protocol in TLS Bridging mode
	ProxyProtocolTLSBridging bool

	// Timeout to wait for PROXY protocol header (set to 0 to have no timeout)
	ProxyProtocolHeaderTimeout time.Duration `zero:"allowed"`

	// Accept PROXY protocol headers with UNKNOWN type
	ProxyProtocolAcceptUnknown bool

	// If REDIRECT_OTHER_PORT is true, and PROTOCOL is set to https an http server
	// will be started on PORT_TO_REDIRECT and it will redirect plain, non-secure http requests to the main
	// ROOT_URL.  Defaults are false for REDIRECT_OTHER_PORT and 80 for
	// PORT_TO_REDIRECT.
	RedirectOtherPort bool
	PortToRedirect    string

	// expect PROXY protocol header on connections to https redirector, defaults to USE_PROXY_PROTOCOL
	RedirectorUseProxyProtocol optional.Option[bool]

	// Minimum supported TLS version, one of TLSv1.0, TLSv1.1, TLSv1.2, TLSv1.3. Unset uses Go's default.
	SSLMinVersion string

	// Maximum supported TLS version, one of TLSv1.0, TLSv1.1, TLSv1.2, TLSv1.3. Unset uses Go's default.
	SSLMaxVersion string

	// Comma-separated list of SSL curve preferences. Unset uses Go's default.
	SSLCurvePreferences []string

	// Comma-separated list of SSL cipher suites. Unset uses Go's default.
	SSLCipherSuites []string

	// Timeout for any write to the connection. (Set to -1 to disable all timeouts.)
	PerWriteTimeout time.Duration `zero:"allowed"`

	// Timeout per Kb written to connections.
	PerWritePerKbTimeout time.Duration `zero:"allowed"`

	// Permission for unix socket
	UnixSocketPermission string

	// Local (DMZ) URL for Gitea workers (such as SSH update) accessing web service. In
	// most cases you do not need to change the default value. Alter it only if
	// your SSH server node is not the same as HTTP node. For different protocol, the default
	// values are different. If `PROTOCOL` is `http+unix`, the default value is `http://unix/`.
	// If `PROTOCOL` is `fcgi` or `fcgi+unix`, the default value is `{PROTOCOL}://{HTTP_ADDR}:{HTTP_PORT}/`.
	// If listen on `0.0.0.0`, the default value is `{PROTOCOL}://localhost:{HTTP_PORT}/`.
	// Otherwise the default value is `{PROTOCOL}://{HTTP_ADDR}:{HTTP_PORT}/`.
	// Most users don't need (and shouldn't) set this value.
	LocalRootURL string `ini:"LOCAL_ROOT_URL"`

	// When making local connections pass the PROXY protocol header, defaults to USE_PROXY_PROTOCOL
	LocalUseProxyProtocol optional.Option[bool]

	// TLS Settings: Either ACME or manual
	// (Other common TLS configuration are found before)
	EnableAcme bool

	// ACME directory URL (e.g. LetsEncrypt's staging/testing URL: https://acme-staging-v02.api.letsencrypt.org/directory)
	// Leave empty to default to LetsEncrypt's (production) URL
	AcmeURL string

	// Explicitly accept the ACME's TOS. The specific TOS cannot be retrieved at the moment.
	AcmeAcceptTOS bool `ini:"ACME_ACCEPTTOS"`

	// If the ACME CA is not in your system's CA trust chain, it can be manually added here
	AcmeCARoot string

	// Email used for the ACME registration service
	// Can be left blank to initialize at first run and use the cached value
	AcmeEmail string

	// ACME profile to request from the CA (e.g. "shortlived" for raw-IP certificates)
	AcmeProfile string

	// External Account Binding (EAB) key ID, required by some CAs. Only used when registering a new ACME account.
	AcmeEABKID string `ini:"ACME_EAB_KID"`

	// EAB MAC key in base64url encoding. Must be set together with ACME_EAB_KID.
	AcmeEABHMAC string `ini:"ACME_EAB_HMAC"` // see loadSecret

	// Alternative location to specify the EAB MAC key. You cannot specify both this and ACME_EAB_HMAC, and must pick one
	AcmeEABHMACURI string `ini:"ACME_EAB_HMAC_URI" example:"file:/etc/gitea/acme_eab_hmac"`

	// ACME live directory (not to be confused with ACME directory URL: ACME_URL)
	// (Refer to caddy's ACME manager https://github.com/caddyserver/certmagic)
	AcmeDirectory string

	// Certificate and key for TLS without ACME (only applicable if ENABLE_ACME=false)
	// Generate steps:
	// $ ./gitea cert -ca=true -duration=8760h0m0s -host=myhost.example.com
	//
	// Or from a .pfx file exported from the Windows certificate store (do
	// not forget to export the private key):
	// $ openssl pkcs12 -in cert.pfx -out cert.pem -nokeys
	// $ openssl pkcs12 -in cert.pfx -out key.pem -nocerts -nodes
	// Paths are relative to CUSTOM_PATH
	CertFile string `example:"https/cert.pem"`
	KeyFile  string `example:"https/key.pem"`

	// Root directory containing templates and static files.
	// default is the path where Gitea is executed
	// Will default to the built-in value _`StaticRootPath`_
	StaticRootPath string `example:""`

	// Default path for App data
	// relative paths will be made absolute with _`AppWorkPath`_
	AppDataPath string

	// Base path for temp files, relative to APP_DATA_PATH, leave empty to use the default managed tmp directory.
	// * For NFS instances: prefer an absolute local path for better writing performance.
	// * For HA and load-balanced instances: use a shared directory for all instances.
	AppTempPath string

	// Enable gzip compression for runtime-generated content, static resources excluded
	EnableGzip bool

	// Application profiling (memory and cpu)
	// For "web" command it listens on localhost:6060
	// For "serve" command it dumps to disk at PPROF_DATA_PATH as (cpuprofile|memprofile)_<username>_<temporary id>
	EnablePprof bool

	// PPROF_DATA_PATH, use an absolute path when you start gitea as service
	// Path is relative to _`AppWorkPath`_
	PprofDataPath string

	// Landing page, can be "home", "explore", "organizations", "login", or any URL such as "/org/repo" or even "https://anotherwebsite.com"
	// The "login" choice is not a security measure but just a UI flow change, use REQUIRE_SIGNIN_VIEW to force users to log in.
	LandingPage string

	// Allow graceful restarts using SIGHUP to fork
	AllowGracefulRestarts bool

	// After a restart the parent will finish ongoing requests before
	// shutting down. Force shutdown if this process takes longer than this delay.
	// set to a negative value to disable
	GracefulHammerTime time.Duration `zero:"allowed"`

	// Allows the setting of a startup timeout and waithint for Windows as SVC service
	// 0 disables this.
	StartupTimeout time.Duration `zero:"allowed"`

	// Static resources, includes resources on custom/, public/ and all uploaded avatars web browser cache time. Note that this cache is disabled when RUN_MODE is "dev". Default is 6h
	StaticCacheTime time.Duration `zero:"allowed"`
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
	declareOptions(rootCfg.Section("server"), "DOMAIN") // it is only used by references in other options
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
