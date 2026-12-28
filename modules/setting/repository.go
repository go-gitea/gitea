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
	// List of prefixes used in Pull Request title to mark them as Work In Progress (matched in a case-insensitive manner)
	WorkInProgressPrefixes []string

	// List of keywords used in Pull Request comments to automatically close a related issue
	CloseKeywords []string

	// List of keywords used in Pull Request comments to automatically reopen a related issue
	ReopenKeywords []string

	// Set default merge style for repository creating, valid options: merge, rebase, rebase-merge, squash, fast-forward-only, manually-merged
	DefaultMergeStyle string `enum:"merge,rebase,rebase-merge,squash,fast-forward-only,manually-merged"`

	// In the default merge message for squash commits include at most this many commits
	DefaultMergeMessageCommitsLimit int

	// In the default merge message for squash commits limit the size of the commit messages to this
	DefaultMergeMessageSize int

	// In the default merge message for squash commits walk all commits to include all authors in the Co-authored-by otherwise just use those in the limited list
	DefaultMergeMessageAllAuthors bool

	// In default merge messages limit the number of approvers listed as Reviewed-by: to this many
	DefaultMergeMessageMaxApprovers int

	// In default merge messages only include approvers who are official
	DefaultMergeMessageOfficialApproversOnly bool

	// Set default squash merge commit message body, valid options: PR_BODY (pull request description), COMMIT_MESSAGES (commit messages), BLANK (none)
	// Repositories store the current value when created or when their settings are next saved, and can change it there.
	DefaultSquashMergeMessage string

	// Add co-authored-by and co-committed-by trailers if committer does not match author
	AddCoCommitterTrailers bool

	// Retarget child pull requests to the parent pull request branch target on merge of parent pull request. It only works on merged PRs where the head and base branch target the same repo.
	RetargetChildrenOnMerge bool

	// Default source for the pull request title when opening a new PR.
	// "first-commit" uses the oldest commit's summary.
	// "auto" uses commit's summary if the PR only has one commit, normalizes the branch name if multiple commits.
	// "branch-name" always uses the PR's branch name.
	DefaultTitleSource string `enum:"first-commit,auto,branch-name"`

	// Branch prefix for merge queue test branches
	MergeQueueBranchPrefix string

	// Delay mergeable check until page view or API access, for pull requests that have not been updated in the specified days when their base branches get updated.
	// Use "-1" to always check all pull requests (old behavior). Use "0" to always delay the checks.
	DelayCheckForInactiveDays int

	// Set the default value for "Delete pull request branch after merge by default" for new repositories
	DefaultDeleteBranchAfterMerge bool
}

type repositoryEditor struct {
	// List of file extensions for which lines should be wrapped in the Monaco editor
	// Separate extensions with a comma. To line wrap files without an extension, add an empty entry (two commas at the end)
	LineWrapExtensions []string
}

type repositoryUpload struct {
	// Whether repository file uploads are enabled. Defaults to `true`
	Enabled bool

	// Comma-separated list of allowed file extensions (`.zip`), mime types (`text/plain`) or wildcard type (`image/*`, `audio/*`, `video/*`). Empty value or `*/*` allows all types.
	AllowedTypes string

	// Max size of each file in megabytes. Defaults to 50MB
	FileMaxSize int64

	// Max number of files per upload. Defaults to 5
	MaxFiles int
}

type repositoryIssue struct {
	// List of reasons why a Pull Request or Issue can be locked
	LockReasons []string

	// Maximum number of pinned Issues per repo
	// Set to 0 to disable pinning Issues
	MaxPinned int
}

type repositoryRelease struct {
	// Comma-separated list of allowed release attachment file extensions (`.zip`), mime types (`text/plain`) or wildcard type (`image/*`, `audio/*`, `video/*`). Empty value or `*/*` allows all types.
	AllowedTypes string

	// Number of releases that are displayed on release page
	DefaultPagingNum int

	// Max size of each release attachment file in megabytes. Defaults to 2GB
	FileMaxSize int64

	// Max number of release attachment files per upload. Defaults to 5
	MaxFiles int
}

type repositorySigning struct {
	// GPG or SSH key to use to sign commits, Defaults to the default - that is the value of git config --get user.signingkey
	// Depending on the value of SIGNING_FORMAT this is either:
	// - openpgp: the GPG key ID
	// - ssh: the path to the ssh public key "/path/to/key.pub": where "/path/to/key" is the private key, use ssh-keygen -t ed25519 to generate a new key pair without password
	// run in the context of the RUN_USER
	// Switch to none to stop signing completely
	SigningKey string

	// If a SIGNING_KEY ID is provided and is not set to default, use the provided Name and Email address as the signer and the signing format.
	// These should match a publicized name and email address for the key. (When SIGNING_KEY is default these are set to
	// the results of git config --get user.name, git config --get user.email and git config --default openpgp --get gpg.format respectively and can only be overridden
	// by setting the SIGNING_KEY ID to the correct ID.)
	SigningName  string
	SigningEmail string

	// SIGNING_FORMAT can be one of:
	// - openpgp (default): use GPG to sign commits
	// - ssh: use SSH to sign commits
	SigningFormat string

	// Sets the default trust model for repositories. Options are: collaborator, committer, collaboratorcommitter
	DefaultTrustModel string

	// Determines when gitea should sign the initial commit when creating a repository
	// Either:
	// - never
	// - pubkey: only sign if the user has a pubkey
	// - twofa: only sign if the user has logged in with twofa
	// - always
	// options other than none and always can be combined as comma separated list
	InitialCommit []string

	// Determines when to sign for CRUD actions
	// - as above
	// - parentsigned: requires that the parent commit is signed.
	CRUDActions []string `ini:"CRUD_ACTIONS"`

	// Determines when to sign Wiki commits
	// - as above
	Wiki []string

	// Determines when to sign on merges
	// - basesigned: require that the parent of commit on the base repo is signed.
	// - commitssigned: require that all the commits in the head branch are signed.
	// - approved: only sign when merging an approved pr to a protected branch
	Merges []string

	// Determines which additional ssh keys are trusted for all signed commits regardless of the user
	// This is useful for ssh signing key rotation.
	// Exposes the provided SIGNING_NAME and SIGNING_EMAIL as the signer, regardless of the SIGNING_FORMAT value.
	// Multiple keys should be comma separated.
	// E.g."ssh-<algorithm> <key>". or "ssh-<algorithm> <key1>, ssh-<algorithm> <key2>".
	TrustedSSHKeys []string   `ini:"TRUSTED_SSH_KEYS"`
	TrustedX509    *X509Trust `ini:"-"`
}

// Repository settings
var (
	Repository = struct {
		// DETECTED_CHARSETS_ORDER tie-break order for detected charsets.
		// If the charsets have equal confidence, tie-breaking will be done by order in this list
		// with charsets earlier in the list chosen in preference to those later.
		// Adding "defaults" will place the unused charsets at that position.
		DetectedCharsetsOrder []string
		DetectedCharsetScore  map[string]int `ini:"-"`

		// Default ANSI charset to override non-UTF-8 charsets to
		AnsiCharset string

		// Force every new repository to be private
		ForcePrivate bool

		// Default privacy setting when creating a new repository, allowed values: last, private, public. Default is last which means the last setting used.
		DefaultPrivate string

		// Default private when using push-to-create
		DefaultPushCreatePrivate bool

		// Global limit of repositories per user, applied at creation time. -1 means no limit
		// Takes precedence over MAX_CREATION_LIMIT when set
		UserMaxCreationLimit int

		// Global limit of repositories per organization, applied at creation time. -1 means no limit
		// Takes precedence over MAX_CREATION_LIMIT when set
		OrgMaxCreationLimit int

		// Preferred Licenses to place at the top of the List
		// The name here must match the filename in options/license or custom/options/license
		PreferredLicenses []string

		// Disable the ability to interact with repositories using the HTTP protocol
		DisableHTTPGit bool

		// Value for Access-Control-Allow-Origin header, default is not to present
		// WARNING: This may be harmful to your website if you do not give it a right value.
		AccessControlAllowOrigin string

		// Force ssh:// clone url instead of scp-style uri when default SSH port is used
		UseCompatSSHURI bool `ini:"USE_COMPAT_SSH_URI"`

		// Scheme of the returned URL for the "go get" response.
		// Default is "https" if DISABLE_HTTP_GIT=false or SSH is disabled, otherwise "ssh".
		GoGetCloneURLProtocol string

		// Close issues as long as a commit on any branch marks it as fixed
		DefaultCloseIssuesViaCommitsInAnyBranch bool

		// Allow users to push local repositories to Gitea and have them automatically created for a user or an org
		EnablePushCreateUser bool
		EnablePushCreateOrg  bool

		// Comma separated list of globally disabled repo units. Allowed values: repo.issues, repo.ext_issues, repo.pulls, repo.wiki, repo.ext_wiki, repo.projects, repo.packages, repo.actions.
		DisabledRepoUnits []string

		// Comma separated list of default new repo units. Allowed values: repo.code, repo.releases, repo.issues, repo.pulls, repo.wiki, repo.projects, repo.packages, repo.actions.
		// Note: Code and Releases can currently not be deactivated. If you specify default repo units you should still list them for future compatibility.
		// External wiki and issue tracker can't be enabled by default as it requires additional settings.
		// Disabled repo units will not be added to new repositories regardless if it is in the default list.
		DefaultRepoUnits []string `example:"repo.code,repo.releases,repo.issues,repo.pulls,repo.wiki,repo.projects,repo.packages,repo.actions"`

		// Comma separated list of default forked repo units.
		// The set of allowed values and rules are the same as DEFAULT_REPO_UNITS.
		DefaultForkRepoUnits []string `example:"repo.code,repo.pulls"`

		// Comma separated list of default mirror repo units.
		// The set of allowed values and rules are the same as DEFAULT_REPO_UNITS.
		DefaultMirrorRepoUnits []string `example:"repo.code,repo.releases,repo.issues,repo.wiki,repo.projects,repo.packages"`

		// Comma separated list of default template repo units.
		// The set of allowed values and rules are the same as DEFAULT_REPO_UNITS.
		DefaultTemplateRepoUnits []string `example:"repo.code,repo.releases,repo.issues,repo.pulls,repo.wiki,repo.projects,repo.packages"`

		// Prefix archive files by placing them in a directory named after the repository
		PrefixArchiveFiles bool

		// Disable migrating feature.
		DisableMigrations bool

		// Disable stars feature.
		DisableStars bool `ini:"DISABLE_STARS"`

		// The default branch name of new repositories
		DefaultBranch string

		// The default Git object format of new repositories. Available values: sha1, sha256.
		DefaultObjectFormat string `enum:"sha1,sha256"`

		// Don't allow download source archive files from UI
		DisableDownloadSourceArchives bool

		// Allow to fork repositories without maximum number limit
		AllowForkWithoutMaximumLimit bool

		// Allow to fork repositories into the same owner (user or organization)
		AllowForkIntoSameOwner bool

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
		DetectedCharsetsOrder:                   DefaultDetectedCharsetsOrder(),
		DetectedCharsetScore:                    map[string]int{},
		AnsiCharset:                             "",
		ForcePrivate:                            false,
		DefaultPrivate:                          RepoCreatingLastUserVisibility,
		DefaultPushCreatePrivate:                true,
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
		Editor: repositoryEditor{
			LineWrapExtensions: strings.Split(".txt,.md,.markdown,.mdown,.mkd,.livemd,", ","),
		},

		// Repository upload settings
		Upload: repositoryUpload{
			Enabled:      true,
			AllowedTypes: "",
			FileMaxSize:  50,
			MaxFiles:     5,
		},

		// Pull request settings
		PullRequest: repositoryPullRequestSettings{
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
		Issue: repositoryIssue{
			LockReasons: strings.Split("Too heated,Off-topic,Spam,Resolved", ","),
			MaxPinned:   3,
		},

		Release: repositoryRelease{
			AllowedTypes:     "",
			DefaultPagingNum: 10,
			FileMaxSize:      2048,
			MaxFiles:         5,
		},

		// Signing settings
		Signing: repositorySigning{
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
	var opts struct {
		// Path to a PEM file of the CAs trusted to verify X.509 (S/MIME) signed commits, relative to CUSTOM_PATH.
		// Empty (default) disables X.509 verification. CRLs in the file revoke the certificates they list.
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
	opts := struct {
		// Root path for storing all repository data. By default, it is set to "{APP_DATA_PATH}/gitea-repositories".
		// A relative path is interpreted as "{AppWorkPath}/{ROOT}" (use AppWorkPath as base path).
		Root string `example:""`

		// The script type this server supports. Usually this is `bash`, but some users report that only `sh` is available.
		ScriptType string

		// Global limit of repositories per user or org, applied at creation time. -1 means no limit
		// To configure independent limits for users and orgs, use USER_MAX_CREATION_LIMIT and ORG_MAX_CREATION_LIMIT
		MaxCreationLimit int
	}{filepath.Join(AppDataPath, "gitea-repositories"), "bash", -1}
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
