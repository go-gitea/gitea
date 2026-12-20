// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/util"
)

type FastImportInit struct {
	Bare         bool
	ObjectFormat string
}

type FastImportFile struct {
	Mode    EntryMode
	Path    string
	Content string
}

type FastImportCommit struct {
	Ref     string
	Parent  string
	Message string
	Files   []FastImportFile

	Author, Committer *Signature
}

type FastImportTag struct {
	Name    string // without the "refs/tags/" prefix
	From    string // the object to tag: a mark like ":1", a ref, an object ID or an expression like "refs/heads/main^{tree}"
	Message string

	Tagger *Signature // nil writes a tag without a "tagger" line
}

// ForceFastImportWithInit is for mainly for testing purpose
func ForceFastImportWithInit(ctx context.Context, repoLocalPath string, commits []FastImportCommit, initOpts ...FastImportInit) (RepositoryFacade, error) {
	repo := gitrepo.RepositoryUnmanaged(repoLocalPath)
	initOpt := util.OptionalArg(initOpts, FastImportInit{Bare: true})
	dirEntries, err := os.ReadDir(repoLocalPath)
	if os.IsNotExist(err) || (err == nil && len(dirEntries) == 0) {
		_ = os.MkdirAll(repoLocalPath, 0o755)
		err := InitRepositoryLocal(ctx, repoLocalPath, initOpt.Bare, util.IfZero(initOpt.ObjectFormat, "sha1"), "")
		if err != nil {
			return nil, err
		}
	}
	return repo, ForceFastImport(ctx, repo, commits)
}

// ForceFastImport is for mainly for testing purpose
func ForceFastImport(ctx context.Context, repo RepositoryFacade, commits []FastImportCommit, tags ...FastImportTag) error {
	buf := &bytes.Buffer{}
	for i, c := range commits {
		_, _ = fmt.Fprintf(buf, "reset %s\n", c.Ref)
		_, _ = fmt.Fprintf(buf, "commit %s\n", c.Ref)
		_, _ = fmt.Fprintf(buf, "mark :%d\n", i+1)

		if c.Author != nil {
			buf.WriteString("author ")
			_ = c.Author.Encode(buf)
			buf.WriteByte('\n')
		}
		if c.Committer != nil {
			buf.WriteString("committer ")
			_ = c.Committer.Encode(buf)
			buf.WriteByte('\n')
		} else {
			// "committer" is required, so we use a default one if not provided
			buf.WriteString("committer Gitea <gitea@example.com> 1500000000 +0000\n")
		}

		msg := util.IfZero(c.Message, fmt.Sprintf("test commit %d", i+1))
		_, _ = fmt.Fprintf(buf, "data %d\n%s\n", len(msg), msg)
		if c.Parent != "" {
			_, _ = fmt.Fprintf(buf, "from %s\n", c.Parent)
		}

		for _, f := range c.Files {
			mode := util.IfZero(f.Mode, EntryModeBlob)
			if mode == EntryModeCommit {
				_, _ = fmt.Fprintf(buf, "M %s %s %s\n", mode.String(), f.Content, f.Path) // a gitlink's content is its commit ID
				continue
			}
			_, _ = fmt.Fprintf(buf, "M %s inline %s\ndata %d\n%s\n", mode.String(), f.Path, len(f.Content), f.Content)
		}
	}
	for i, tag := range tags {
		_, _ = fmt.Fprintf(buf, "tag %s\n", tag.Name)
		_, _ = fmt.Fprintf(buf, "from %s\n", tag.From)
		if tag.Tagger != nil {
			buf.WriteString("tagger ")
			_ = tag.Tagger.Encode(buf)
			buf.WriteByte('\n')
		}
		msg := util.IfZero(tag.Message, fmt.Sprintf("test tag %d", i+1))
		_, _ = fmt.Fprintf(buf, "data %d\n%s\n", len(msg), msg)
	}
	buf.WriteString("done\n")
	_, _, err := gitcmd.NewCommand("fast-import").AddArguments("--force", "--done").
		WithRepo(repo).WithStdinBytes(buf.Bytes()).
		RunStdString(ctx)
	return err
}
