// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"gitea.dev/modules/git/gitcmd"
	giturl "gitea.dev/modules/git/url"
	"gitea.dev/modules/util"
)

// GetRemoteAddress returns remote url of git repository in the repoPath with special remote name
func GetRemoteAddress(ctx context.Context, repo RepositoryFacade, remoteName string) (string, error) {
	cmd := gitcmd.NewCommand("remote", "get-url").AddDynamicArguments(remoteName)
	result, _, err := cmd.WithRepo(repo).RunStdString(ctx)
	if err != nil {
		return "", err
	}

	if len(result) > 0 {
		result = result[:len(result)-1]
	}
	return result, nil
}

// ErrInvalidCloneAddr represents a "InvalidCloneAddr" kind of error.
type ErrInvalidCloneAddr struct {
	Host               string
	IsURLError         bool
	IsInvalidPath      bool
	IsProtocolInvalid  bool
	IsPermissionDenied bool
	IsAuthNotSupported bool
	LocalPath          bool
	Reason             error // set for site admins only, it names resolved addresses
}

// IsErrInvalidCloneAddr checks if an error is a ErrInvalidCloneAddr.
func IsErrInvalidCloneAddr(err error) bool {
	_, ok := err.(*ErrInvalidCloneAddr)
	return ok
}

func (err *ErrInvalidCloneAddr) Error() string {
	if err.IsInvalidPath {
		return fmt.Sprintf("migration/cloning from '%s' is not allowed: the provided path is invalid", err.Host)
	}
	if err.IsProtocolInvalid {
		return fmt.Sprintf("migration/cloning from '%s' is not allowed: the provided url protocol is not allowed", err.Host)
	}
	if err.IsPermissionDenied {
		return fmt.Sprintf("migration/cloning from '%s' is not allowed.", err.Host)
	}
	if err.IsAuthNotSupported {
		return fmt.Sprintf("migration/cloning from '%s' is not allowed: username and password are not supported for SSH addresses", err.Host)
	}
	if err.IsURLError {
		return fmt.Sprintf("migration/cloning from '%s' is not allowed: the provided url is invalid", err.Host)
	}

	return fmt.Sprintf("migration/cloning from '%s' is not allowed", err.Host)
}

func (err *ErrInvalidCloneAddr) Unwrap() error {
	return util.ErrInvalidArgument
}

// IsRemoteNotExistError checks whether a "git remote" subcommand failed because the remote does not exist
func IsRemoteNotExistError(err error) bool {
	return gitcmd.IsErrorExitCode(err, 2)
}

const sshAddrChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._~:/@[]+-"

// ParseRemoteAddr checks if given remote address is valid,
// and returns composed URL with needed username and password.
func ParseRemoteAddr(remoteAddr, authUsername, authPassword string) (string, error) {
	remoteAddr = strings.TrimSpace(remoteAddr)

	u, err := giturl.ParseGitURL(remoteAddr)
	if err != nil {
		return "", &ErrInvalidCloneAddr{IsURLError: true, Host: remoteAddr}
	}

	switch u.Scheme {
	case "http", "https", "git":
		if len(authUsername)+len(authPassword) > 0 {
			u.User = url.UserPassword(authUsername, authPassword)
		}
		return u.URL.String(), nil
	case "ssh":
		_, urlHasPassword := u.User.Password()
		if len(authUsername)+len(authPassword) > 0 || urlHasPassword {
			return "", &ErrInvalidCloneAddr{IsAuthNotSupported: true, Host: remoteAddr}
		}
		// ssh's ProxyCommand puts the host in a shell command
		if decoded, err := url.PathUnescape(remoteAddr); err != nil || strings.ContainsFunc(decoded, func(r rune) bool { return !strings.ContainsRune(sshAddrChars, r) }) {
			return "", &ErrInvalidCloneAddr{IsURLError: true, Host: remoteAddr}
		}
		return remoteAddr, nil
	default:
		return remoteAddr, nil
	}
}
