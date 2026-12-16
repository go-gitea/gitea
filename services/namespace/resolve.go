// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package namespace

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
)

// noGroupsTTL is short because a node with a memory cache does not see another node's first group until it expires
const noGroupsTTL = 60

func hasGroupsCacheKey(lowerOwnerName string) string {
	return cache.SafeCacheKey("org-has-groups:", lowerOwnerName)
}

// ForgetOwner drops the cached answer to whether the owner has groups, after its first group is created,
// its last group is deleted or the owner is renamed
func ForgetOwner(ownerName string) {
	cache.Remove(hasGroupsCacheKey(strings.ToLower(ownerName)))
}

func ownerHasGroups(ctx context.Context, lowerOwnerName string) (bool, error) {
	c := cache.GetCache()
	if c == nil || setting.CacheService.TTL <= 0 {
		return organization.OwnerNameHasGroups(ctx, lowerOwnerName)
	}
	key := hasGroupsCacheKey(lowerOwnerName)
	if v, ok := c.Get(key); ok {
		return v == "1", nil
	}
	has, err := organization.OwnerNameHasGroups(ctx, lowerOwnerName)
	if err != nil {
		return false, err
	}
	if has {
		_ = c.Put(key, "1", setting.CacheService.TTLSeconds())
	} else {
		_ = c.Put(key, "0", noGroupsTTL)
	}
	return has, nil
}

// Match describes a request path that names a repository or a group through groups
type Match struct {
	Prefix      string // the escaped "/owner/group/.../name" part of the request path, without the sub-path
	GroupID     int64  // the group the path walked to
	ViaRedirect bool   // a segment was an old name of a renamed or moved group
	IsGroup     bool   // the path names a group page, not a repository
	Private     bool   // the path went through a private group
}

type matchContextKey struct{}

func WithMatch(ctx context.Context, m *Match) context.Context {
	return context.WithValue(ctx, matchContextKey{}, m)
}

// MatchFromContext returns the match of the current request, or nil if its path was not rewritten
func MatchFromContext(ctx context.Context) *Match {
	m, _ := ctx.Value(matchContextKey{}).(*Match)
	return m
}

// ResolvePath rewrites an escaped route path like "/owner/group/sub/repo/rest" to "/owner/repo/rest",
// or "/owner/group/sub[/-/rest]" to "/owner/-/group/{id}[/rest]".
// It is structural: it only looks at group names, so it neither checks permissions nor reveals anything.
// It returns a nil match when the path does not go through a group, which includes "/owner/repo" aliases.
func ResolvePath(ctx context.Context, routePath string) (string, *Match, error) {
	segments := strings.Split(strings.TrimPrefix(routePath, "/"), "/")
	if len(segments) < 2 || segments[1] == "-" || segments[1] == "" {
		return routePath, nil, nil
	}
	ownerName, err := url.PathUnescape(segments[0])
	if err != nil || ownerName == "-" || user_model.IsUsableUsername(ownerName) != nil {
		return routePath, nil, nil //nolint:nilerr // not an owner path
	}
	lowerOwnerName := strings.ToLower(ownerName)
	if has, err := ownerHasGroups(ctx, lowerOwnerName); err != nil || !has {
		return routePath, nil, err
	}

	// a path names at most GroupMaxDepth groups and then the repository or "-"
	lowerNames := make([]string, 0, organization.GroupMaxDepth)
	for _, seg := range segments[1:min(len(segments), organization.GroupMaxDepth+1)] {
		name, err := url.PathUnescape(seg)
		if err != nil {
			break
		}
		lowerNames = append(lowerNames, strings.ToLower(name))
	}
	if len(lowerNames) == 0 {
		return routePath, nil, nil
	}
	w, err := WalkGroups(ctx, lowerOwnerName, lowerNames)
	if err != nil || w.Walked == 0 {
		return routePath, nil, err
	}
	match := &Match{GroupID: w.GroupID, ViaRedirect: w.ViaRedirect, Private: w.Private}

	i := w.Walked + 1 // the index of the first segment after the groups
	groupPage := "/" + segments[0] + "/-/group/" + strconv.FormatInt(match.GroupID, 10)
	switch {
	case i == len(segments):
		match.IsGroup = true
		match.Prefix = "/" + strings.Join(segments, "/")
		return groupPage, match, nil
	case segments[i] == "-":
		match.IsGroup = true
		match.Prefix = "/" + strings.Join(segments[:i], "/")
		if rest := strings.Join(segments[i+1:], "/"); rest != "" {
			groupPage += "/" + rest
		}
		return groupPage, match, nil
	default:
		if w.Private {
			// a private path only leads to its own repositories, so that it cannot be told apart from a missing one through others
			if groupID, found, err := RepoGroupID(ctx, lowerOwnerName, segments[i]); err != nil || !found || groupID != w.GroupID {
				return routePath, nil, err
			}
		}
		match.Prefix = "/" + strings.Join(segments[:i+1], "/")
		return "/" + segments[0] + "/" + strings.Join(segments[i:], "/"), match, nil
	}
}

// GroupWalk is how far WalkGroups got through a path of group names
type GroupWalk struct {
	GroupID     int64 // the last group reached
	Walked      int   // how many names were walked, 0 if the first name is no group
	ViaRedirect bool  // whether an old name of a renamed or moved group was followed
	Private     bool  // whether the last group, and so the path, is private
}

// WalkGroups follows lower-case group names, or old names of renamed or moved groups, from the owner's top level
func WalkGroups(ctx context.Context, lowerOwnerName string, lowerNames []string) (w GroupWalk, err error) {
	if len(lowerNames) == 0 {
		return w, nil
	}
	candidates, err := organization.FindGroupPathCandidates(ctx, lowerOwnerName, lowerNames)
	if err != nil {
		return w, err
	}
	find := func(parentID int64, name string, redirect bool) *organization.GroupPathCandidate {
		for _, c := range candidates {
			if c.ParentID == parentID && c.LowerName == name && (c.ID == 0) == redirect {
				return c
			}
		}
		return nil
	}
	for _, name := range lowerNames {
		c := find(w.GroupID, name, false)
		if c != nil {
			w.GroupID = c.ID
		} else if c = find(w.GroupID, name, true); c != nil {
			w.GroupID, w.ViaRedirect = c.RedirectTo, true
		} else {
			break
		}
		private := c.Visibility == structs.VisibleTypePrivate // a private group has no public subgroups, so the last group decides
		if w.Private && !private {                            // only an old path through a former private parent turns public, which must not reveal that parent
			return GroupWalk{}, nil
		}
		w.Private = private
		w.Walked++
	}
	return w, nil
}

// RepoGroupID returns the group of the repository that an escaped path segment like "name", "name.git" or "name.rss" names
func RepoGroupID(ctx context.Context, lowerOwnerName, segment string) (int64, bool, error) {
	name, err := url.PathUnescape(segment)
	if err != nil {
		return 0, false, nil //nolint:nilerr // not a repository name
	}
	name = strings.ToLower(name)
	for _, suffix := range []string{".git", ".wiki", ".rss", ".atom"} {
		name = strings.TrimSuffix(name, suffix)
	}
	return repo_model.GetRepositoryGroupIDByName(ctx, lowerOwnerName, name)
}
