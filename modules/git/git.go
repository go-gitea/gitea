// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gitea.dev/modules/cache"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/tempdir"
	"gitea.dev/modules/testlogger"

	"github.com/hashicorp/go-version"
)

const RequiredVersion = "2.43.0" // the minimum Git version required

type Features struct {
	gitVersion *version.Version

	SupportedObjectFormats []ObjectFormat // sha1, sha256
}

type GlobalConfigStruct struct {
	DiffOrderFile string
}

var (
	defaultFeatures *Features
	GlobalConfig    *GlobalConfigStruct
)

func (f *Features) CheckVersionAtLeast(atLeast string) bool {
	return f.gitVersion.Compare(version.Must(version.NewVersion(atLeast))) >= 0
}

// VersionInfo returns git version information
func (f *Features) VersionInfo() string {
	return f.gitVersion.Original()
}

func DefaultFeatures() *Features {
	if defaultFeatures == nil {
		if !setting.IsProd || setting.IsInTesting {
			log.Warn("git.DefaultFeatures is called before git.InitXxx, initializing with default values")
		}
		if err := InitSimple(); err != nil {
			log.Fatal("git.InitSimple failed: %v", err)
		}
	}
	return defaultFeatures
}

func loadGitVersionFeatures() (*Features, error) {
	stdout, _, runErr := gitcmd.NewCommand("version").RunStdString(context.Background())
	if runErr != nil {
		return nil, fmt.Errorf(`failed to run command "git version": %w`, runErr)
	}

	ver, err := parseGitVersionLine(strings.TrimSpace(stdout))
	if err != nil {
		return nil, fmt.Errorf(`failed to parse output of command "git version": %w`, err)
	}

	features := &Features{gitVersion: ver}
	features.SupportedObjectFormats = []ObjectFormat{Sha1ObjectFormat, Sha256ObjectFormat}
	return features, nil
}

func parseGitVersionLine(s string) (*version.Version, error) {
	fields := strings.Fields(s)
	if len(fields) < 3 {
		return nil, fmt.Errorf("invalid git version: %q", s)
	}

	// version output is like: "git version {versionString}"
	// versionString can be:
	// * "2.5.3"
	// * "2.29.3.windows.1"
	// * "2.28.0.618.gf4bc123cb7": https://github.com/go-gitea/gitea/issues/12731
	versionString := fields[2]
	versionFields := strings.Split(versionString, ".")
	if len(versionFields) > 3 {
		versionFields = versionFields[:3]
	}
	ver, err := version.NewVersion(strings.Join(versionFields, "."))
	if err != nil {
		return nil, fmt.Errorf("invalid git version: %q: %w", s, err)
	}
	return ver, nil
}

func checkGitVersionCompatibility(gitVer *version.Version) error {
	badVersions := []struct {
		Version *version.Version
		Reason  string
	}{
		{version.Must(version.NewVersion("2.43.1")), "regression bug of GIT_FLUSH"},
	}
	for _, bad := range badVersions {
		if gitVer.Equal(bad.Version) {
			return errors.New(bad.Reason)
		}
	}
	return nil
}

func ensureGitVersion() error {
	if !DefaultFeatures().CheckVersionAtLeast(RequiredVersion) {
		moreHint := "get git: https://git-scm.com/downloads"
		return fmt.Errorf("installed git version %q is not supported, Gitea requires git version >= %q, %s", DefaultFeatures().gitVersion.Original(), RequiredVersion, moreHint)
	}
	if err := checkGitVersionCompatibility(DefaultFeatures().gitVersion); err != nil {
		return fmt.Errorf("installed git version %s has a known compatibility issue with Gitea: %w, please upgrade (or downgrade) git", DefaultFeatures().gitVersion.String(), err)
	}
	return nil
}

// InitSimple initializes git module with a very simple step, no config changes, no global command arguments.
// This method doesn't change anything to filesystem. At the moment, it is only used by some Gitea sub-commands.
func InitSimple() error {
	if setting.Git.HomePath == "" {
		return errors.New("unable to init Git's HomeDir, incorrect initialization of the setting and git modules")
	}

	if defaultFeatures != nil && (!setting.IsProd || setting.IsInTesting) {
		log.Warn("git module has been initialized already, duplicate init may work but it's better to fix it")
	}

	if err := gitcmd.SetExecutablePath(setting.Git.Path); err != nil {
		return err
	}

	var err error
	defaultFeatures, err = loadGitVersionFeatures()
	if err != nil {
		return err
	}
	if err = ensureGitVersion(); err != nil {
		return err
	}

	// when git works with gnupg (commit signing), there should be a stable home for gnupg commands
	if _, ok := os.LookupEnv("GNUPGHOME"); !ok {
		_ = os.Setenv("GNUPGHOME", defaultGnupgHome())
	}
	return nil
}

// InitFull initializes git module with version check and change global variables, sync gitconfig.
// It should only be called once at the beginning of the program initialization (TestMain/GlobalInitInstalled) as this code makes unsynchronized changes to variables.
func InitFull() (err error) {
	if err = InitSimple(); err != nil {
		return err
	}
	// remove keyboxd's stale lock, gpg times out on it after a hostname change, like on container restarts
	gnupgHome := filepath.Join(gitcmd.HomeDir(), ".gnupg")
	switch os.Getenv("GNUPGHOME") {
	case defaultGnupgHome(), gnupgHome:
		_ = os.Remove(filepath.Join(gnupgHome, "public-keys.d", "pubring.db.lock"))
	}
	ctx := context.Background()
	if err = syncGitConfig(ctx); err != nil {
		return err
	}
	abbrev, _ := configGet(ctx, "core.abbrev")
	if n, err := strconv.Atoi(abbrev); err == nil && n >= 7 { // markup only links hashes of at least 7 characters
		setting.GitConfig.ShortHashLength = n
	}
	return nil
}

// RunGitTests helps to init the git module and run tests.
// FIXME: GIT-PACKAGE-DEPENDENCY: the dependency is not right, setting.Git.HomePath is initialized in this package but used in gitcmd package
func RunGitTests(m interface{ Run() int }) {
	os.Exit(runGitTests(m))
}

func runGitTests(m interface{ Run() int }) int {
	_ = cache.Init()
	gitHomePath, cleanup, err := tempdir.OsTempDir("gitea-test").MkdirTempRandom("git-home")
	if err != nil {
		return testlogger.MainErrorf("unable to create temp dir: %v", err)
	}
	defer cleanup()

	setting.Git.HomePath = gitHomePath
	if err = InitFull(); err != nil {
		return testlogger.MainErrorf("failed to call Init: %v", err)
	}
	return m.Run()
}

func LockConfigAndDo(ctx context.Context, repo RepositoryFacade, fn func(ctx context.Context) error) error {
	return globallock.LockAndDo(ctx, "repo-config:"+repo.GitRepoManagedID(), fn)
}
