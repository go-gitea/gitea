// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// HasTagPathCollision reports whether a written ref spelled differently from the reserved tags shares one's loose ref path or directory on dir's filesystem, like a case variant on a case-insensitive one.
func HasTagPathCollision(dir string, written []RefName, reservedTags []string) (bool, error) {
	if len(written) == 0 || len(reservedTags) == 0 {
		return false, nil
	}
	reserved := make([]string, 0, len(reservedTags))
	for _, tag := range reservedTags {
		reserved = append(reserved, RefNameFromTag(tag).String())
	}
	var candidates []string
	for _, ref := range written {
		name := ref.String()
		if IsValidRefPattern(name) && !slices.ContainsFunc(reserved, func(r string) bool {
			return r == name || strings.HasPrefix(r, name+"/") || strings.HasPrefix(name, r+"/")
		}) {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 0 {
		return false, nil
	}
	probeDir, err := os.MkdirTemp(dir, "ref-probe-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(probeDir)
	created, lookedUp := candidates, reserved
	if len(created) > len(lookedUp) {
		created, lookedUp = lookedUp, created
	}
	for _, name := range created {
		path := filepath.Join(probeDir, filepath.FromSlash(name))
		if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
			_ = os.WriteFile(path, nil, 0o600)
		}
	}
	for _, name := range lookedUp {
		_, err := os.Lstat(filepath.Join(probeDir, filepath.FromSlash(name)))
		if err == nil || errors.Is(err, syscall.ENOTDIR) {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}
