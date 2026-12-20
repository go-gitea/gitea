// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"time"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/util"

	"github.com/syndtr/goleveldb/leveldb/errors"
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

// FastImportCommit TODO: can rename it to FastImportBlock in the future
type FastImportCommit struct {
	Ref string

	AnnotatedTag string

	From    string
	Message string

	Author, Committer *Signature
	Tagger            *Signature

	Files []FastImportFile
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
func ForceFastImport(ctx context.Context, repo RepositoryFacade, commits []FastImportCommit) error {
	buf := &bytes.Buffer{}

	emitFrom := func(from string) {
		if from != "" {
			_, _ = fmt.Fprintf(buf, "from %s\n", from)
		}
	}
	emitData := func(data string) {
		_, _ = fmt.Fprintf(buf, "data %d\n%s\n", len(data), data)
	}
	dummyDoer := &Signature{Name: "Gitea", Email: "gitea@example.com", When: time.Unix(1500000000, 0)}
	emitDoer := func(cmd string, doer *Signature) {
		if doer != nil {
			buf.WriteString(cmd + " ")
			_ = doer.Encode(buf)
			buf.WriteByte('\n')
		}
	}

	for i, c := range commits {
		if c.AnnotatedTag != "" {
			_, _ = fmt.Fprintf(buf, "tag %s\n", c.AnnotatedTag)
			emitFrom(c.From)
			emitDoer("tagger", c.Tagger)
			emitData(util.IfZero(c.Message, fmt.Sprintf("test tag %d", i+1)))
		} else if c.Ref != "" {
			_, _ = fmt.Fprintf(buf, "commit %s\n", c.Ref)
			_, _ = fmt.Fprintf(buf, "mark :%d\n", i+1)
			emitDoer("author", c.Author)
			emitDoer("committer", util.IfZero(c.Committer, dummyDoer))
			emitData(util.IfZero(c.Message, fmt.Sprintf("test commit %d", i+1)))
			emitFrom(c.From)
			for _, f := range c.Files {
				mode := util.IfZero(f.Mode, EntryModeBlob)
				if mode == EntryModeCommit {
					_, _ = fmt.Fprintf(buf, "M %s %s %s\n", mode.String(), f.Content, f.Path) // a submodule's content is its commit ID
					continue
				}
				_, _ = fmt.Fprintf(buf, "M %s inline %s\ndata %d\n%s\n", mode.String(), f.Path, len(f.Content), f.Content)
			}
		} else {
			return errors.New("empty ref is not supported")
		}
	}
	buf.WriteString("done\n")
	_, _, err := gitcmd.NewCommand("fast-import").AddArguments("--force", "--done").
		WithRepo(repo).WithStdinBytes(buf.Bytes()).
		RunStdString(ctx)
	return err
}
