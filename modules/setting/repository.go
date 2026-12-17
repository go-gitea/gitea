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

// Repository settings
var (
	Repository = struct {
		DetectedCharsetsOrder                   []string
		DetectedCharsetScore                    map[string]int `ini:"-"`
		AnsiCharset                             string
		ForcePrivate                            bool
		DefaultPrivate                          string
		DefaultPushCreatePrivate                bool
		MaxCreationLimit                        int
		UserMaxCreationLimit                    int
		OrgMaxCreationLimit                     int
		PreferredLicenses                       []string
		DisableHTTPGit                          bool
		AccessControlAllowOrigin                string
		UseCompatSSHURI                         bool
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
		DefaultObjectFormat                     string
		DisableDownloadSourceArchives           bool
		AllowForkWithoutMaximumLimit            bool
		AllowForkIntoSameOwner                  bool

		// Repository editor settings
		Editor struct {
			LineWrapExtensions []string
		} `ini:"-"`

		// Repository upload settings
		Upload struct {
			Enabled      bool
			AllowedTypes string
			FileMaxSize  int64
			MaxFiles     int
		} `ini:"-"`

		// Pull request settings
		PullRequest struct {
			WorkInProgressPrefixes                   []string
			CloseKeywords                            []string
			ReopenKeywords                           []string
			DefaultMergeStyle                        string
			DefaultMergeMessageCommitsLimit          int
			DefaultMergeMessageSize                  int
			DefaultMergeMessageAllAuthors            bool
			DefaultMergeMessageMaxApprovers          int
			DefaultMergeMessageOfficialApproversOnly bool
			DefaultSquashMergeMessage                string
			AddCoCommitterTrailers                   bool
			RetargetChildrenOnMerge                  bool
			DelayCheckForInactiveDays                int
			DefaultDeleteBranchAfterMerge            bool
			DefaultTitleSource                       string
			MergeQueueBranchPrefix                   string
		} `ini:"repository.pull-request"`

		// Issue Setting
		Issue struct {
			LockReasons []string
			MaxPinned   int
		} `ini:"repository.issue"`

		Release struct {
			AllowedTypes     string
			DefaultPagingNum int
			FileMaxSize      int64
			MaxFiles         int
		} `ini:"repository.release"`

		Signing struct {
			SigningKey        string
			SigningName       string
			SigningEmail      string
			SigningFormat     string
			InitialCommit     []string
			CRUDActions       []string `ini:"CRUD_ACTIONS"`
			Merges            []string
			Wiki              []string
			DefaultTrustModel string
			TrustedSSHKeys    []string   `ini:"TRUSTED_SSH_KEYS"`
			TrustedX509       *X509Trust `ini:"-"`
		} `ini:"repository.signing"`
	}{
		DetectedCharsetsOrder:                   DefaultDetectedCharsetsOrder(),
		DetectedCharsetScore:                    map[string]int{},
		AnsiCharset:                             "",
		ForcePrivate:                            false,
		DefaultPrivate:                          RepoCreatingLastUserVisibility,
		DefaultPushCreatePrivate:                true,
		MaxCreationLimit:                        -1,
		UserMaxCreationLimit:                    -1,
		OrgMaxCreationLimit:                     -1,
		PreferredLicenses:                       []string{"Apache License 2.0", "MIT License"},
		DisableHTTPGit:                          false,
		AccessControlAllowOrigin:                "",
		UseCompatSSHURI:                         false,
		DefaultCloseIssuesViaCommitsInAnyBranch: false,
		EnablePushCreateUser:                    false,
		EnablePushCreateOrg:                     false,
		DisabledRepoUnits:                       []string{},
		DefaultRepoUnits:                        []string{},
		DefaultForkRepoUnits:                    []string{},
		DefaultMirrorRepoUnits:                  []string{},
		DefaultTemplateRepoUnits:                []string{},
		PrefixArchiveFiles:                      true,
		DisableMigrations:                       false,
		DisableStars:                            false,
		DefaultBranch:                           "main",
		DefaultObjectFormat:                     "sha1",
		AllowForkWithoutMaximumLimit:            true,

		// Repository editor settings
		Editor: struct {
			LineWrapExtensions []string
		}{
			LineWrapExtensions: strings.Split(".txt,.md,.markdown,.mdown,.mkd,.livemd,", ","),
		},

		// Repository upload settings
		Upload: struct {
			Enabled      bool
			AllowedTypes string
			FileMaxSize  int64
			MaxFiles     int
		}{
			Enabled:      true,
			AllowedTypes: "",
			FileMaxSize:  50,
			MaxFiles:     5,
		},

		// Pull request settings
		PullRequest: struct {
			WorkInProgressPrefixes                   []string
			CloseKeywords                            []string
			ReopenKeywords                           []string
			DefaultMergeStyle                        string
			DefaultMergeMessageCommitsLimit          int
			DefaultMergeMessageSize                  int
			DefaultMergeMessageAllAuthors            bool
			DefaultMergeMessageMaxApprovers          int
			DefaultMergeMessageOfficialApproversOnly bool
			DefaultSquashMergeMessage                string
			AddCoCommitterTrailers                   bool
			RetargetChildrenOnMerge                  bool
			DelayCheckForInactiveDays                int
			DefaultDeleteBranchAfterMerge            bool
			DefaultTitleSource                       string
			MergeQueueBranchPrefix                   string
		}{
			WorkInProgressPrefixes: []string{"WIP:", "[WIP]"},
			// Same as GitHub. See
			// https://help.github.com/articles/closing-issues-via-commit-messages
			CloseKeywords:                            strings.Split("close,closes,closed,fix,fixes,fixed,resolve,resolves,resolved", ","),
			ReopenKeywords:                           strings.Split("reopen,reopens,reopened", ","),
			DefaultMergeStyle:                        "merge",
			DefaultMergeMessageCommitsLimit:          50,
			DefaultMergeMessageSize:                  5 * 1024,
			DefaultMergeMessageAllAuthors:            false,
			DefaultMergeMessageMaxApprovers:          10,
			DefaultMergeMessageOfficialApproversOnly: true,
			DefaultSquashMergeMessage:                "PR_BODY",
			AddCoCommitterTrailers:                   true,
			RetargetChildrenOnMerge:                  true,
			DelayCheckForInactiveDays:                7,
			DefaultDeleteBranchAfterMerge:            true,
			DefaultTitleSource:                       RepoPRTitleSourceAuto,
			MergeQueueBranchPrefix:                   "gitea-merge-queue/",
		},

		// Issue settings
		Issue: struct {
			LockReasons []string
			MaxPinned   int
		}{
			LockReasons: strings.Split("Too heated,Off-topic,Spam,Resolved", ","),
			MaxPinned:   3,
		},

		Release: struct {
			AllowedTypes     string
			DefaultPagingNum int
			FileMaxSize      int64
			MaxFiles         int
		}{
			AllowedTypes:     "",
			DefaultPagingNum: 10,
			FileMaxSize:      2048,
			MaxFiles:         5,
		},

		// Signing settings
		Signing: struct {
			SigningKey        string
			SigningName       string
			SigningEmail      string
			SigningFormat     string
			InitialCommit     []string
			CRUDActions       []string `ini:"CRUD_ACTIONS"`
			Merges            []string
			Wiki              []string
			DefaultTrustModel string
			TrustedSSHKeys    []string   `ini:"TRUSTED_SSH_KEYS"`
			TrustedX509       *X509Trust `ini:"-"`
		}{
			SigningKey:        "default",
			SigningName:       "",
			SigningEmail:      "",
			SigningFormat:     "openpgp", // git.SigningKeyFormatOpenPGP
			InitialCommit:     []string{"always"},
			CRUDActions:       []string{"pubkey", "twofa", "parentsigned"},
			Merges:            []string{"pubkey", "twofa", "basesigned", "commitssigned"},
			Wiki:              []string{"never"},
			DefaultTrustModel: "collaborator",
			TrustedSSHKeys:    []string{},
		},
	}
	RepoRootPath string
	ScriptType   = "bash"
)

func DefaultDetectedCharsetsOrder() []string {
	return []string{
		"UTF-8",
		"UTF-16BE",
		"UTF-16LE",
		"UTF-32BE",
		"UTF-32LE",
		"ISO-8859-1",
		"windows-1252",
		"ISO-8859-2",
		"windows-1250",
		"ISO-8859-5",
		"ISO-8859-6",
		"ISO-8859-7",
		"windows-1253",
		"ISO-8859-8-I",
		"windows-1255",
		"ISO-8859-8",
		"windows-1251",
		"windows-1256",
		"KOI8-R",
		"ISO-8859-9",
		"windows-1254",
		"Shift_JIS",
		"GB18030",
		"EUC-JP",
		"EUC-KR",
		"Big5",
		"ISO-2022-JP",
		"ISO-2022-KR",
		"ISO-2022-CN",
	}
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
	trustedCA := rootCfg.Section("repository.signing").Key("TRUSTED_X509_CA").String()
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

func loadRepositoryFrom(rootCfg ConfigProvider) {
	var err error
	// Determine and create root git repository path.
	sec := rootCfg.Section("repository")
	Repository.DisableHTTPGit = sec.Key("DISABLE_HTTP_GIT").MustBool()
	Repository.UseCompatSSHURI = sec.Key("USE_COMPAT_SSH_URI").MustBool()
	Repository.GoGetCloneURLProtocol = sec.Key("GO_GET_CLONE_URL_PROTOCOL").String()
	// MAX_CREATION_LIMIT is a shortcut that sets the default for the two per-type limits below.
	// USER_/ORG_MAX_CREATION_LIMIT take precedence when explicitly set.
	Repository.MaxCreationLimit = sec.Key("MAX_CREATION_LIMIT").MustInt(-1)                                   // FIXME: INI-MUST-SIDE-EFFECT
	Repository.UserMaxCreationLimit = sec.Key("USER_MAX_CREATION_LIMIT").MustInt(Repository.MaxCreationLimit) // FIXME: INI-MUST-SIDE-EFFECT
	Repository.OrgMaxCreationLimit = sec.Key("ORG_MAX_CREATION_LIMIT").MustInt(Repository.MaxCreationLimit)   // FIXME: INI-MUST-SIDE-EFFECT
	Repository.DefaultBranch = sec.Key("DEFAULT_BRANCH").MustString(Repository.DefaultBranch)
	RepoRootPath = sec.Key("ROOT").MustString(filepath.Join(AppDataPath, "gitea-repositories"))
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
	ScriptType = sec.Key("SCRIPT_TYPE").MustString("bash")

	if _, err := exec.LookPath(ScriptType); err != nil {
		log.Warn("SCRIPT_TYPE %q is not on the current PATH. Are you sure that this is the correct SCRIPT_TYPE?", ScriptType)
	}

	if err = sec.MapTo(&Repository); err != nil {
		log.Fatal("Failed to map Repository settings: %v", err)
	} else if err = rootCfg.Section("repository.editor").MapTo(&Repository.Editor); err != nil {
		log.Fatal("Failed to map Repository.Editor settings: %v", err)
	} else if err = rootCfg.Section("repository.upload").MapTo(&Repository.Upload); err != nil {
		log.Fatal("Failed to map Repository.Upload settings: %v", err)
	} else if err = rootCfg.Section("repository.pull-request").MapTo(&Repository.PullRequest); err != nil {
		log.Fatal("Failed to map Repository.PullRequest settings: %v", err)
	}

	if !slices.Contains([]string{"BLANK", "COMMIT_MESSAGES", "PR_BODY"}, Repository.PullRequest.DefaultSquashMergeMessage) { // uppercase unlike other config values, to match GitHub's squash_merge_commit_message which the API also uses
		log.Fatal("Invalid repository.pull-request.DEFAULT_SQUASH_MERGE_MESSAGE: %s", Repository.PullRequest.DefaultSquashMergeMessage)
	}
	Repository.PullRequest.MergeQueueBranchPrefix = strings.Trim(Repository.PullRequest.MergeQueueBranchPrefix, "/") + "/" // validated in mergequeue.Init

	if !rootCfg.Section("packages").Key("ENABLED").MustBool(Packages.Enabled) {
		Repository.DisabledRepoUnits = append(Repository.DisabledRepoUnits, "repo.packages")
	}

	if !rootCfg.Section("actions").Key("ENABLED").MustBool(Actions.Enabled) {
		Repository.DisabledRepoUnits = append(Repository.DisabledRepoUnits, "repo.actions")
	}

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
