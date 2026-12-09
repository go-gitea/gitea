// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/git/foreachref"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
)

// TagPrefix tags prefix path on the repository
const TagPrefix = "refs/tags/"

// CreateTag create one tag in the repository
func (repo *Repository) CreateTag(ctx context.Context, name, revision string) error {
	_, _, err := gitcmd.NewCommand("tag").AddDashesAndList(name, revision).WithRepo(repo).RunStdString(ctx)
	return err
}

// CreateAnnotatedTag create one annotated tag in the repository
func (repo *Repository) CreateAnnotatedTag(ctx context.Context, name, message, revision string) error {
	cmd := gitcmd.NewCommand("tag", "--annotate")
	if err := AddObjectMessageArgument(cmd, ObjectTag, message); err != nil {
		return err
	}
	_, _, err := cmd.AddDashesAndList(name, revision).WithRepo(repo).RunStdString(ctx)
	return err
}

// GetTagNameBySHA returns the name of a tag from its tag object SHA or commit SHA
func (repo *Repository) GetTagNameBySHA(ctx context.Context, sha string) (string, error) {
	if len(sha) < 5 {
		return "", fmt.Errorf("SHA is too short: %s", sha)
	}

	stdout, _, err := gitcmd.NewCommand("show-ref", "--tags", "-d").WithRepo(repo).RunStdString(ctx)
	if err != nil {
		return "", err
	}

	tagRefs := strings.SplitSeq(stdout, "\n")
	for tagRef := range tagRefs {
		if len(strings.TrimSpace(tagRef)) > 0 {
			fields := strings.Fields(tagRef)
			if strings.HasPrefix(fields[0], sha) && strings.HasPrefix(fields[1], TagPrefix) {
				name := fields[1][len(TagPrefix):]
				// annotated tags show up twice, we should only return if is not the ^{} ref
				if !strings.HasSuffix(name, "^{}") {
					return name, nil
				}
			}
		}
	}
	return "", ErrNotExist{ID: sha}
}

// GetTagID returns the object ID for a tag (annotated tags have both an object SHA AND a commit SHA)
func (repo *Repository) GetTagID(ctx context.Context, name string) (string, error) {
	stdout, _, err := gitcmd.NewCommand("show-ref", "--tags").AddDashesAndList(name).WithRepo(repo).RunStdString(ctx)
	if err != nil {
		return "", err
	}
	// Make sure exact match is used: "v1" != "release/v1"
	for line := range strings.SplitSeq(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "refs/tags/"+name {
			return fields[0], nil
		}
	}
	return "", ErrNotExist{ID: name}
}

// GetTag returns a Git tag by given name.
func (repo *Repository) GetTag(ctx context.Context, name string) (*Tag, error) {
	idStr, err := repo.GetTagID(ctx, name)
	if err != nil {
		return nil, err
	}

	id, err := NewIDFromString(idStr)
	if err != nil {
		return nil, err
	}

	tag, err := repo.getTag(ctx, id, name)
	if err != nil {
		return nil, err
	}
	return tag, nil
}

// GetTagWithID returns a Git tag by given name and ID
func (repo *Repository) GetTagWithID(ctx context.Context, idStr, name string) (*Tag, error) {
	id, err := NewIDFromString(idStr)
	if err != nil {
		return nil, err
	}

	tag, err := repo.getTag(ctx, id, name)
	if err != nil {
		return nil, err
	}
	return tag, nil
}

// GetTagInfos returns the tags sorted by time and their total, page 0 returns all tags without messages and signatures
func (repo *Repository) GetTagInfos(ctx context.Context, page, pageSize int) ([]*Tag, int, error) {
	tags, err := repo.getTagInfosByRefPatterns(ctx, false, "refs/tags")
	if err != nil {
		return nil, 0, err
	}

	sortTagsByTime(tags)
	tagsTotal := len(tags)
	tags = util.PaginateSlice(tags, page, pageSize)
	if page == 0 || len(tags) == 0 {
		return tags, tagsTotal, nil
	}

	// a full ref name only matches itself as a pattern: no glob characters, and "a" and "a/b" can't coexist
	refNames := make([]string, len(tags))
	tagIndexes := make(map[string]int, len(tags))
	for i, tag := range tags {
		refNames[i] = TagPrefix + tag.Name
		tagIndexes[tag.Name] = i
	}
	tagsWithContents, err := repo.getTagInfosByRefPatterns(ctx, true, refNames...)
	if err != nil {
		return nil, 0, err
	}
	for _, tag := range tagsWithContents {
		if i, ok := tagIndexes[tag.Name]; ok {
			tags[i] = tag
		}
	}
	return tags, tagsTotal, nil
}

var tagInfosMaxContentsSize = 16 * 1024 * 1024 // bounds the memory of one tag list page

// getTagInfosByRefPatterns returns the tags matching the 'git for-each-ref' patterns, withContents adds their messages and signatures and drops the tags beyond tagInfosMaxContentsSize.
func (repo *Repository) getTagInfosByRefPatterns(ctx context.Context, withContents bool, refPatterns ...string) ([]*Tag, error) {
	// Generally, refname:short should be equal to refname:lstrip=2 except core.warnAmbiguousRefs is used to select the strict abbreviation mode.
	// https://git-scm.com/docs/git-for-each-ref#Documentation/git-for-each-ref.txt-refname
	fields := []string{"objecttype", "refname:lstrip=2", "object", "objectname", "creator", "committerdate:unix", "*committerdate:unix"}
	if withContents {
		fields = append(fields, "contents", "contents:signature")
	}
	forEachRefFmt := foreachref.NewFormat(fields...)

	var tags []*Tag
	contentsSize := 0
	cmd := gitcmd.NewCommand("for-each-ref")
	stdoutReader, stdoutReaderClose := cmd.MakeStdoutPipe()
	defer stdoutReaderClose()
	err := cmd.AddOptionFormat("--format=%s", forEachRefFmt.Flag()).
		AddOptionFormat("--sort=%s", util.Iif(withContents, "-creatordate", "-*creatordate")). // with contents, the budget follows the page order of sortTagsByTime
		AddDynamicArguments(refPatterns...).
		WithRepo(repo).
		WithPipelineFunc(func(context gitcmd.Context) error {
			parser := forEachRefFmt.Parser(stdoutReader)
			for {
				ref := parser.Next()
				if ref == nil {
					break
				}
				if contentsSize += len(ref["contents"]); contentsSize > tagInfosMaxContentsSize {
					continue
				}

				tag, err := parseTagRef(ref)
				if err != nil {
					return fmt.Errorf("getTagInfosByRefPatterns: parse tag: %w", err)
				}
				tags = append(tags, tag)
			}
			if err := parser.Err(); err != nil {
				return fmt.Errorf("getTagInfosByRefPatterns: parse output: %w", err)
			}
			return nil
		}).
		RunWithStderr(ctx)
	return tags, err
}

// parseTagRef parses a tag from a 'git for-each-ref'-produced reference.
func parseTagRef(ref map[string]string) (tag *Tag, err error) {
	tag = &Tag{
		Type: ref["objecttype"],
		Name: ref["refname:lstrip=2"],
	}

	tag.ID, err = NewIDFromString(ref["objectname"])
	if err != nil {
		return nil, fmt.Errorf("parse objectname '%s': %w", ref["objectname"], err)
	}

	if tag.Type == "commit" {
		// lightweight tag
		tag.Object = tag.ID
	} else {
		// annotated tag
		tag.Object, err = NewIDFromString(ref["object"])
		if err != nil {
			return nil, fmt.Errorf("parse object '%s': %w", ref["object"], err)
		}
	}

	tag.Tagger = parseSignatureFromCommitLine(ref["creator"])
	tag.MessageRaw = ref["contents"]

	// a lightweight tag reports the commit date directly, an annotated one only behind the dereferencing "*"
	if committerDate := util.IfZero(ref["*committerdate:unix"], ref["committerdate:unix"]); committerDate != "" {
		seconds, err := strconv.ParseInt(committerDate, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse committerdate '%s': %w", committerDate, err)
		}
		tag.CommitDate = time.Unix(seconds, 0)
	}

	// strip any signature if present in contents field
	_, tag.MessageRaw, _ = parsePayloadSignature(util.UnsafeStringToBytes(tag.MessageRaw), 0)

	// annotated tag with GPG signature
	if tag.Type == "tag" && ref["contents:signature"] != "" {
		payload := fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger %s\n\n%s", tag.Object, tag.Name, ref["creator"], tag.MessageRaw)
		tag.Signature = &CommitSignature{
			Signature: ref["contents:signature"],
			Payload:   payload,
		}
	}

	return tag, nil
}

// GetAnnotatedTag returns a Git tag by its SHA, must be an annotated tag
func (repo *Repository) GetAnnotatedTag(ctx context.Context, sha string) (*Tag, error) {
	id, err := NewIDFromString(sha)
	if err != nil {
		return nil, err
	}

	// Tag type must be "tag" (annotated) and not a "commit" (lightweight) tag
	if tagType, err := repo.GetTagType(ctx, id); err != nil {
		return nil, err
	} else if ObjectType(tagType) != ObjectTag {
		// not an annotated tag
		return nil, ErrNotExist{ID: id.String()}
	}

	// Get tag name
	name, err := repo.GetTagNameBySHA(ctx, id.String())
	if err != nil {
		return nil, err
	}

	tag, err := repo.getTag(ctx, id, name)
	if err != nil {
		return nil, err
	}
	return tag, nil
}

// IsTagExist returns true if given tag exists in the repository.
func (repo *Repository) IsTagExist(ctx context.Context, name string) bool {
	if repo == nil || name == "" {
		return false
	}

	return repo.IsReferenceExist(ctx, TagPrefix+name)
}

// GetTagType gets the type of the tag, either commit (simple) or tag (annotated)
func (repo *Repository) GetTagType(ctx context.Context, id ObjectID) (string, error) {
	batch, cancel, err := repo.CatFileBatch()
	if err != nil {
		return "", err
	}
	defer cancel()
	info, err := batch.QueryInfo(id.String())
	if err != nil {
		if IsErrNotExist(err) {
			return "", ErrNotExist{ID: id.String()}
		}
		return "", err
	}
	return info.Type, nil
}

func (repo *Repository) getTag(ctx context.Context, tagID ObjectID, name string) (*Tag, error) {
	t, ok := repo.tagCache.Get(tagID.String())
	if ok {
		log.Debug("Hit cache: %s", tagID)
		tagClone := *t
		tagClone.Name = name // This is necessary because lightweight tags may have same id
		return &tagClone, nil
	}

	tp, err := repo.GetTagType(ctx, tagID)
	if err != nil {
		return nil, err
	}

	// Get the commit ID and tag ID (may be different for annotated tag) for the returned tag object
	commitIDStr, err := repo.GetTagCommitID(ctx, name)
	if err != nil {
		// every tag should have a commit ID so return all errors
		return nil, err
	}
	commitID, err := NewIDFromString(commitIDStr)
	if err != nil {
		return nil, err
	}

	// If type is "commit, the tag is a lightweight tag
	if ObjectType(tp) == ObjectCommit {
		commit, err := repo.GetCommit(ctx, commitIDStr)
		if err != nil {
			return nil, err
		}
		tag := &Tag{
			Name:          name,
			ID:            tagID,
			Object:        commitID,
			Type:          tp,
			Tagger:        commit.Committer,
			CommitMessage: commit.CommitMessage,
		}

		repo.tagCache.Set(tagID.String(), tag)
		return tag, nil
	}

	// The tag is an annotated tag with a message.
	batch, cancel, err := repo.CatFileBatch()
	if err != nil {
		return nil, err
	}
	defer cancel()

	info, rd, err := batch.QueryContent(tagID.String())
	if err != nil {
		if errors.Is(err, io.EOF) || IsErrNotExist(err) {
			return nil, ErrNotExist{ID: tagID.String()}
		}
		return nil, err
	}
	typ, size := info.Type, info.Size
	if typ != "tag" {
		if err := DiscardFull(rd, size+1); err != nil {
			return nil, err
		}
		return nil, ErrNotExist{ID: tagID.String()}
	}

	// then we need to parse the tag and load the commit
	limitReader, limitDiscard := limitDiscardReader(rd, info.Size, MaxGitObjectSize)
	data, err := io.ReadAll(limitReader)
	if err != nil {
		return nil, err
	}
	if err = limitDiscard(); err != nil {
		return nil, err
	}
	_, err = rd.Discard(1)
	if err != nil {
		return nil, err
	}

	tag, err := parseTagData(tagID.Type(), data)
	if err != nil {
		return nil, err
	}

	tag.Name = name
	tag.ID = tagID
	tag.Type = tp

	repo.tagCache.Set(tagID.String(), tag)
	return tag, nil
}
