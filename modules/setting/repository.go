// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
)

// enumerates all the policy repository creating
const (
	RepoCreatingLastUserVisibility = "last"
	RepoCreatingPrivate            = "private"
	RepoCreatingPublic             = "public"
)

// enumerates the values for [repository.pull-request] DEFAULT_TITLE_SOURCE
const (
	RepoPRTitleSourceFirstCommit = "first-commit"
	RepoPRTitleSourceAuto        = "auto"
	RepoPRTitleSourceBranchName  = "branch-name"
)

// ItemsPerPage maximum items per page in forks, watchers and stars of a repo
const ItemsPerPage = 40

type repositoryPullRequestSettings struct {
	WorkInProgressPrefixes                   []string
	CloseKeywords                            []string
	ReopenKeywords                           []string
	DefaultMergeStyle                        string `enum:"merge,rebase,rebase-merge,squash,fast-forward-only,manually-merged"`
	DefaultMergeMessageCommitsLimit          int
	DefaultMergeMessageSize                  int
	DefaultMergeMessageAllAuthors            bool
	DefaultMergeMessageMaxApprovers          int
	DefaultMergeMessageOfficialApproversOnly bool
	DefaultSquashMergeMessage                string
	AddCoCommitterTrailers                   bool
	RetargetChildrenOnMerge                  bool
	DefaultTitleSource                       string `enum:"first-commit,auto,branch-name"`
	MergeQueueBranchPrefix                   string
	DelayCheckForInactiveDays                int
	DefaultDeleteBranchAfterMerge            bool
}

type repositoryEditor struct {
	LineWrapExtensions []string
}

type repositoryUpload struct {
	Enabled      bool
	AllowedTypes string
	FileMaxSize  int64
	MaxFiles     int
}

type repositoryIssue struct {
	LockReasons []string
	MaxPinned   int
}

type repositoryRelease struct {
	AllowedTypes     string
	DefaultPagingNum int
	FileMaxSize      int64
	MaxFiles         int
}

type repositorySigning struct {
	SigningKey        string
	SigningName       string
	SigningEmail      string
	SigningFormat     string
	DefaultTrustModel string
	InitialCommit     []string
	CRUDActions       []string `ini:"CRUD_ACTIONS"`
	Wiki              []string
	Merges            []string
	TrustedSSHKeys    []string   `ini:"TRUSTED_SSH_KEYS"`
	TrustedX509       *X509Trust `ini:"-"`
}

// Repository settings
var (
	Repository = withDefaults(struct {
		DetectedCharsetsOrder                   []string
		DetectedCharsetScore                    map[string]int `ini:"-"`
		AnsiCharset                             string
		ForcePrivate                            bool
		DefaultPrivate                          string
		DefaultPushCreatePrivate                bool
		UserMaxCreationLimit                    int
		OrgMaxCreationLimit                     int
		PreferredLicenses                       []string
		DisableHTTPGit                          bool
		AccessControlAllowOrigin                string
		UseCompatSSHURI                         bool `ini:"USE_COMPAT_SSH_URI"`
		GoGetCloneURLProtocol                   string
		DefaultCloseIssuesViaCommitsInAnyBranch bool
		EnablePushCreateUser                    bool
		EnablePushCreateOrg                     bool
		DisabledRepoUnits                       []string
		DefaultRepoUnits                        []string
		DefaultForkRepoUnits                    []string
		DefaultMirrorRepoUnits                  []string
		DefaultTemplateRepoUnits                []string
		PrefixArchiveFiles                      bool
		DisableMigrations                       bool
		DisableStars                            bool `ini:"DISABLE_STARS"`
		DefaultBranch                           string
		DefaultObjectFormat                     string `enum:"sha1,sha256"`
		DisableDownloadSourceArchives           bool
		AllowForkWithoutMaximumLimit            bool
		AllowForkIntoSameOwner                  bool

		// Repository editor settings
		Editor repositoryEditor `ini:"-"`

		// Repository upload settings
		Upload repositoryUpload `ini:"-"`

		// Pull request settings
		PullRequest repositoryPullRequestSettings `ini:"repository.pull-request"`

		// Issue Setting
		Issue   repositoryIssue   `ini:"repository.issue"`
		Release repositoryRelease `ini:"repository.release"`
		Signing repositorySigning `ini:"repository.signing"`
	}{
		DetectedCharsetScore: map[string]int{},
		// Repository editor settings
		Editor: withDefaults(repositoryEditor{}, "repository.editor"),
		// Repository upload settings
		Upload: withDefaults(repositoryUpload{}, "repository.upload"),
	}, "repository")
	RepoRootPath string
	ScriptType   = "bash"
)

func DefaultDetectedCharsetsOrder() []string {
	return withDefaults(struct{ DetectedCharsetsOrder []string }{}, "repository").DetectedCharsetsOrder
}

type X509Trust struct {
	Roots   *x509.CertPool
	revoked container.Set[string]
}

func ParseX509Trust(content []byte) (*X509Trust, error) {
	trust := &X509Trust{Roots: x509.NewCertPool(), revoked: container.Set[string]{}}
	blocks := 0
	for block, rest := pem.Decode(content); block != nil; block, rest = pem.Decode(rest) {
		blocks++
		switch block.Type {
		case "CERTIFICATE":
			if cert, err := x509.ParseCertificate(block.Bytes); err == nil { // skipped like AppendCertsFromPEM does, OS bundles may hold certificates Go rejects
				trust.Roots.AddCert(cert)
			}
		case "X509 CRL":
			crl, err := x509.ParseRevocationList(block.Bytes)
			if err != nil {
				return nil, err
			}
			for _, entry := range crl.RevokedCertificateEntries {
				trust.revoked.Add(string(crl.RawIssuer) + entry.SerialNumber.Text(16))
			}
		}
	}
	if blocks != bytes.Count(append([]byte{'\n'}, content...), []byte("\n-----BEGIN ")) {
		return nil, errors.New("malformed PEM block") // pem.Decode skips it, which would silently drop a CRL
	}
	if trust.Roots.Equal(x509.NewCertPool()) {
		return nil, errors.New("no PEM certificate found")
	}
	return trust, nil
}

func (trust *X509Trust) IsRevoked(cert *x509.Certificate) bool {
	return trust.revoked.Contains(string(cert.RawIssuer) + cert.SerialNumber.Text(16))
}

func loadTrustedX509From(rootCfg ConfigProvider) {
	Repository.Signing.TrustedX509 = nil
	var opts struct {
		TrustedX509CA string `ini:"TRUSTED_X509_CA"`
	}
	mustMapSetting(rootCfg, "repository.signing", &opts)
	trustedCA := opts.TrustedX509CA
	if trustedCA == "" {
		return
	}
	if !filepath.IsAbs(trustedCA) {
		trustedCA = filepath.Join(CustomPath, trustedCA)
	}
	content, err := os.ReadFile(trustedCA)
	if err != nil {
		log.Fatal("Failed to read [repository.signing].TRUSTED_X509_CA: %v", err)
	}
	if Repository.Signing.TrustedX509, err = ParseX509Trust(content); err != nil {
		log.Fatal("Failed to parse [repository.signing].TRUSTED_X509_CA %q: %v", trustedCA, err)
	}
}

var defaultRepository = Repository

func loadRepositoryFrom(rootCfg ConfigProvider) {
	Repository = defaultRepository
	// Determine and create root git repository path.
	// MAX_CREATION_LIMIT is a shortcut that sets the default for the two per-type limits below.
	// USER_/ORG_MAX_CREATION_LIMIT take precedence when explicitly set.
	opts := withDefaults(struct {
		Root             string
		ScriptType       string
		MaxCreationLimit int
	}{Root: filepath.Join(AppDataPath, "gitea-repositories")}, "repository")
	mustMapSetting(rootCfg, "repository", &opts)
	Repository.UserMaxCreationLimit = opts.MaxCreationLimit
	Repository.OrgMaxCreationLimit = opts.MaxCreationLimit
	RepoRootPath, ScriptType = opts.Root, opts.ScriptType
	if !filepath.IsAbs(RepoRootPath) {
		RepoRootPath = filepath.Join(AppWorkPath, RepoRootPath)
	} else {
		RepoRootPath = filepath.Clean(RepoRootPath)
	}

	checkOverlappedPath("[repository].ROOT", RepoRootPath)

	defaultDetectedCharsetsOrder := make([]string, 0, len(Repository.DetectedCharsetsOrder))
	for _, charset := range Repository.DetectedCharsetsOrder {
		defaultDetectedCharsetsOrder = append(defaultDetectedCharsetsOrder, strings.ToLower(strings.TrimSpace(charset)))
	}

	if _, err := exec.LookPath(ScriptType); err != nil {
		log.Warn("SCRIPT_TYPE %q is not on the current PATH. Are you sure that this is the correct SCRIPT_TYPE?", ScriptType)
	}

	mustMapSetting(rootCfg, "repository", &Repository)
	mustMapSetting(rootCfg, "repository.editor", &Repository.Editor)
	mustMapSetting(rootCfg, "repository.upload", &Repository.Upload)
	mustMapSetting(rootCfg, "repository.pull-request", &Repository.PullRequest)

	if !slices.Contains([]string{"BLANK", "COMMIT_MESSAGES", "PR_BODY"}, Repository.PullRequest.DefaultSquashMergeMessage) { // uppercase unlike other config values, to match GitHub's squash_merge_commit_message which the API also uses
		log.Fatal("Invalid repository.pull-request.DEFAULT_SQUASH_MERGE_MESSAGE: %s", Repository.PullRequest.DefaultSquashMergeMessage)
	}
	Repository.PullRequest.MergeQueueBranchPrefix = strings.Trim(Repository.PullRequest.MergeQueueBranchPrefix, "/") + "/" // validated in mergequeue.Init

	// Handle default trustmodel settings
	Repository.Signing.DefaultTrustModel = strings.ToLower(strings.TrimSpace(Repository.Signing.DefaultTrustModel))
	if Repository.Signing.DefaultTrustModel == "default" {
		Repository.Signing.DefaultTrustModel = "collaborator"
	}

	// Handle preferred charset orders
	preferred := make([]string, 0, len(Repository.DetectedCharsetsOrder))
	for _, charset := range Repository.DetectedCharsetsOrder {
		canonicalCharset := strings.ToLower(strings.TrimSpace(charset))
		preferred = append(preferred, canonicalCharset)
		// remove it from the defaults
		for i, charset := range defaultDetectedCharsetsOrder {
			if charset == canonicalCharset {
				defaultDetectedCharsetsOrder = append(defaultDetectedCharsetsOrder[:i], defaultDetectedCharsetsOrder[i+1:]...)
				break
			}
		}
	}

	i := 0
	for _, charset := range preferred {
		// Add the defaults
		if charset == "defaults" {
			for _, charset := range defaultDetectedCharsetsOrder {
				canonicalCharset := strings.ToLower(strings.TrimSpace(charset))
				if _, has := Repository.DetectedCharsetScore[canonicalCharset]; !has {
					Repository.DetectedCharsetScore[canonicalCharset] = i
					i++
				}
			}
			continue
		}
		if _, has := Repository.DetectedCharsetScore[charset]; !has {
			Repository.DetectedCharsetScore[charset] = i
			i++
		}
	}
}
