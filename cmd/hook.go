// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/private"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"

	"github.com/urfave/cli/v3"
)

const (
	hookBatchSize = 500
)

func newHookCommand() *cli.Command {
	return &cli.Command{
		Name:        "hook",
		Usage:       "(internal) Should only be called by Git",
		Hidden:      true, // internal commands shouldn't be visible
		Description: "Delegate commands to corresponding Git hooks",
		Before:      PrepareConsoleLoggerLevel(log.FATAL),
		Commands: []*cli.Command{
			newHookSubCommand("pre-receive", "Delegate pre-receive Git hook", runHookPreReceive),
			newHookSubCommand("update", "Delegate update Git hook", runHookUpdate),
			newHookSubCommand("post-receive", "Delegate post-receive Git hook", runHookPostReceive),
			// Note: new hook since git 2.29
			newHookSubCommand("proc-receive", "Delegate proc-receive Git hook", runHookProcReceive),
		},
	}
}

func newHookSubCommand(name, usage string, action cli.ActionFunc) *cli.Command {
	return &cli.Command{
		Name:        name,
		Usage:       usage,
		Description: "This command should only be called by Git",
		Action:      action,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name: "debug",
			},
		},
	}
}

type delayWriter struct {
	internal io.Writer
	buf      *bytes.Buffer
	timer    *time.Timer
}

func newDelayWriter(internal io.Writer, delay time.Duration) *delayWriter {
	timer := time.NewTimer(delay)
	return &delayWriter{
		internal: internal,
		buf:      &bytes.Buffer{},
		timer:    timer,
	}
}

func (d *delayWriter) Write(p []byte) (n int, err error) {
	if d.buf != nil {
		select {
		case <-d.timer.C:
			_, err := d.internal.Write(d.buf.Bytes())
			if err != nil {
				return 0, err
			}
			d.buf = nil
			return d.internal.Write(p)
		default:
			return d.buf.Write(p)
		}
	}
	return d.internal.Write(p)
}

func (d *delayWriter) WriteString(s string) (n int, err error) {
	if d.buf != nil {
		select {
		case <-d.timer.C:
			_, err := d.internal.Write(d.buf.Bytes())
			if err != nil {
				return 0, err
			}
			d.buf = nil
			return d.internal.Write([]byte(s))
		default:
			return d.buf.WriteString(s)
		}
	}
	return d.internal.Write([]byte(s))
}

func (d *delayWriter) Close() error {
	stopped := d.timer.Stop()
	if stopped || d.buf == nil {
		return nil
	}
	_, err := d.internal.Write(d.buf.Bytes())
	d.buf = nil
	return err
}

func parseGitHookCommitRefLine(line string) (oldCommitID, newCommitID string, refFullName git.RefName, ok bool) {
	fields := strings.Split(line, " ")
	if len(fields) != 3 {
		return "", "", "", false
	}
	return fields[0], fields[1], git.RefName(fields[2]), true
}

func checkHookEnv(ctx context.Context) (bool, error) {
	if len(os.Getenv("SSH_ORIGINAL_COMMAND")) == 0 {
		if setting.OnlyAllowPushIfGiteaEnvironmentSet {
			return false, fail(ctx, `Rejecting changes as Gitea environment not set.
If you are pushing over SSH you must push with a key managed by
Gitea or set your environment appropriately.`, "")
		}
		return false, nil
	}
	return true, nil
}

func parseHookEnv() (ownerName, repoName string, opts private.HookOptions) {
	// the environment is set by serv command
	isWiki, _ := strconv.ParseBool(os.Getenv(repo_module.EnvRepoIsWiki))
	ownerName = os.Getenv(repo_module.EnvRepoUsername)
	repoName = os.Getenv(repo_module.EnvRepoName)
	userID, _ := strconv.ParseInt(os.Getenv(repo_module.EnvPusherID), 10, 64)
	prID, _ := strconv.ParseInt(os.Getenv(repo_module.EnvPRID), 10, 64)

	opts = private.HookOptions{
		IsWiki: isWiki,

		GitAlternativeObjectDirectories: os.Getenv(private.GitAlternativeObjectDirectories),
		GitObjectDirectory:              os.Getenv(private.GitObjectDirectory),
		GitQuarantinePath:               os.Getenv(private.GitQuarantinePath),
		GitPushOptions:                  pushOptions(),

		PullRequestID: prID,

		UserID:          userID,
		UserName:        os.Getenv(repo_module.EnvPusherName),
		UserExtDoerData: os.Getenv(repo_module.EnvPusherExtDoerData),
	}
	return ownerName, repoName, opts
}

func newHookOutputWriter() (io.Writer, func()) {
	if setting.Git.VerbosePush {
		if setting.Git.VerbosePushDelay > 0 {
			dWriter := newDelayWriter(os.Stdout, setting.Git.VerbosePushDelay)
			return dWriter, func() { _ = dWriter.Close() }
		}
		return os.Stdout, func() {}
	}
	return io.Discard, func() {}
}

func scanHookRefBatches(
	ctx context.Context,
	skip bool,
	out io.Writer,
	progressChar string,
	flush func(oldCommitIDs, newCommitIDs []string, refFullNames []git.RefName, isLast bool) error,
) (int, error) {
	oldCommitIDs := make([]string, 0, hookBatchSize)
	newCommitIDs := make([]string, 0, hookBatchSize)
	refFullNames := make([]git.RefName, 0, hookBatchSize)
	total := 0

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		if skip {
			continue
		}

		oldCommitID, newCommitID, refFullName, ok := parseGitHookCommitRefLine(scanner.Text())
		if !ok {
			continue
		}

		total++
		oldCommitIDs = append(oldCommitIDs, oldCommitID)
		newCommitIDs = append(newCommitIDs, newCommitID)
		refFullNames = append(refFullNames, refFullName)
		_, _ = fmt.Fprint(out, progressChar)

		if len(refFullNames) >= hookBatchSize {
			if err := flush(oldCommitIDs, newCommitIDs, refFullNames, false); err != nil {
				return total, err
			}
			oldCommitIDs = oldCommitIDs[:0]
			newCommitIDs = newCommitIDs[:0]
			refFullNames = refFullNames[:0]
		}
	}
	if err := scanner.Err(); err != nil {
		return total, fail(ctx, "Hook failed: stdin read error", "scanner error: %v", err)
	}
	if len(refFullNames) > 0 {
		if err := flush(oldCommitIDs, newCommitIDs, refFullNames, true); err != nil {
			return total, err
		}
	}
	return total, nil
}

func runHookPreReceive(ctx context.Context, c *cli.Command) error {
	setup(ctx, c.Bool("debug"))

	ok, err := checkHookEnv(ctx)
	if !ok || err != nil {
		return err
	}

	ownerName, repoName, hookOptions := parseHookEnv()
	out, closeOut := newHookOutputWriter()
	defer closeOut()

	// TODO: support news feeds for wiki
	total, err := scanHookRefBatches(ctx, hookOptions.IsWiki, out, "*", func(oldCommitIDs, newCommitIDs []string, refFullNames []git.RefName, isLast bool) error {
		fmt.Fprintf(out, " Checking %d references\n", len(refFullNames))
		hookOptions.OldCommitIDs = oldCommitIDs
		hookOptions.NewCommitIDs = newCommitIDs
		hookOptions.RefFullNames = refFullNames
		extra := private.HookPreReceive(ctx, ownerName, repoName, hookOptions)
		if extra.HasError() {
			batchType := "batch"
			if isLast {
				batchType = "last"
			}
			return fail(ctx, extra.UserMsg, "HookPreReceive(%s) failed: %v", batchType, extra.Error)
		}
		return nil
	})
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Checked %d references in total\n", total)
	return nil
}

// runHookUpdate avoid to do heavy operations on update hook because it will be
// invoked for every ref update which does not like pre-receive and post-receive
func runHookUpdate(_ context.Context, c *cli.Command) error {
	// Update is empty and is kept only for backwards compatibility
	if len(os.Args) < 3 {
		return nil
	}
	refName := git.RefName(os.Args[len(os.Args)-3])
	if refName.IsPull() {
		// ignore update to refs/pull/xxx/head, so we don't need to output any information
		os.Exit(1)
	}
	return nil
}

func runHookPostReceive(ctx context.Context, c *cli.Command) error {
	setup(ctx, c.Bool("debug"))

	// First of all run update-server-info no matter what
	if err := gitcmd.NewCommand("update-server-info").RunWithStderr(ctx); err != nil {
		return fmt.Errorf("failed to call 'git update-server-info': %w", err)
	}

	ok, err := checkHookEnv(ctx)
	if !ok || err != nil {
		return err
	}

	out, closeOut := newHookOutputWriter()
	defer closeOut()

	repoUser, repoName, hookOptions := parseHookEnv()
	results := make([]private.HookPostReceiveBranchResult, 0)

	defer func() {
		hookPrintResults(results)
	}()

	// wiki doesn't need "post-receive" at the moment
	_, err = scanHookRefBatches(ctx, hookOptions.IsWiki, out, ".", func(oldCommitIDs, newCommitIDs []string, refFullNames []git.RefName, _ bool) error {
		_, _ = fmt.Fprintf(out, " Processing %d references\n", len(refFullNames))
		hookOptions.OldCommitIDs = oldCommitIDs
		hookOptions.NewCommitIDs = newCommitIDs
		hookOptions.RefFullNames = refFullNames
		resp, extra := private.HookPostReceive(ctx, repoUser, repoName, hookOptions)
		if extra.HasError() {
			return fail(ctx, extra.UserMsg, "HookPostReceive failed: %v", extra.Error)
		}
		results = append(results, resp.Results...)
		return nil
	})
	return err
}

func hookPrintResults(results []private.HookPostReceiveBranchResult) {
	for _, res := range results {
		hookPrintResult(res.Message, res.Create, res.Branch, res.URL)
	}
}

func hookPrintResult(output, isCreate bool, branch, url string) {
	if !output {
		return
	}
	fmt.Fprintln(os.Stderr, "")
	if isCreate {
		fmt.Fprintf(os.Stderr, "Create a new pull request for '%s':\n", branch)
		fmt.Fprintf(os.Stderr, "  %s\n", url)
	} else {
		fmt.Fprint(os.Stderr, "Visit the existing pull request:\n")
		fmt.Fprintf(os.Stderr, "  %s\n", url)
	}
	fmt.Fprintln(os.Stderr, "")
	_ = os.Stderr.Sync()
}

func pushOptions() map[string]string {
	opts := make(map[string]string)
	if pushCount, err := strconv.Atoi(os.Getenv(private.GitPushOptionCount)); err == nil {
		for idx := range pushCount {
			opt := os.Getenv(fmt.Sprintf("GIT_PUSH_OPTION_%d", idx))
			kv := strings.SplitN(opt, "=", 2)
			if len(kv) == 2 {
				opts[kv[0]] = kv[1]
			}
		}
	}
	return opts
}

func runHookProcReceive(ctx context.Context, c *cli.Command) error {
	setup(ctx, c.Bool("debug"))

	ok, err := checkHookEnv(ctx)
	if !ok || err != nil {
		return err
	}

	reader := bufio.NewReader(os.Stdin)
	repoUser := os.Getenv(repo_module.EnvRepoUsername)
	isWiki, _ := strconv.ParseBool(os.Getenv(repo_module.EnvRepoIsWiki))
	repoName := os.Getenv(repo_module.EnvRepoName)
	pusherID, _ := strconv.ParseInt(os.Getenv(repo_module.EnvPusherID), 10, 64)

	// 1. Version and features negotiation.
	// S: PKT-LINE(version=1\0push-options atomic...) / PKT-LINE(version=1\n)
	// S: flush-pkt
	// H: PKT-LINE(version=1\0push-options...)
	// H: flush-pkt

	rs, err := readPktLine(ctx, reader, pktLineTypeData)
	if err != nil {
		return err
	}

	const VersionHead string = "version=1"

	var (
		hasPushOptions bool
		response       = []byte(VersionHead)
		requestOptions []string
	)

	index := bytes.IndexByte(rs.Data, byte(0))
	if index >= len(rs.Data) {
		return fail(ctx, "Protocol: format error", "pkt-line: format error %s", rs.Data)
	}

	if index < 0 {
		if len(rs.Data) == 10 && rs.Data[9] == '\n' {
			index = 9
		} else {
			return fail(ctx, "Protocol: format error", "pkt-line: format error %s", rs.Data)
		}
	}

	if string(rs.Data[0:index]) != VersionHead {
		return fail(ctx, "Protocol: version error", "Received unsupported version: %s", string(rs.Data[0:index]))
	}
	requestOptions = strings.Split(string(rs.Data[index+1:]), " ")

	for _, option := range requestOptions {
		if strings.HasPrefix(option, "push-options") {
			response = append(response, byte(0))
			response = append(response, []byte("push-options")...)
			hasPushOptions = true
		}
	}
	response = append(response, '\n')

	_, err = readPktLine(ctx, reader, pktLineTypeFlush)
	if err != nil {
		return err
	}

	err = writeDataPktLine(ctx, os.Stdout, response)
	if err != nil {
		return err
	}

	err = writeFlushPktLine(ctx, os.Stdout)
	if err != nil {
		return err
	}

	// 2. receive commands from server.
	// S: PKT-LINE(<old-oid> <new-oid> <ref>)
	// S: ... ...
	// S: flush-pkt
	// # [receive push-options]
	// S: PKT-LINE(push-option)
	// S: ... ...
	// S: flush-pkt
	hookOptions := private.HookOptions{
		IsWiki: isWiki,

		GitPushOptions: make(map[string]string),

		UserID:          pusherID,
		UserName:        os.Getenv(repo_module.EnvPusherName),
		UserExtDoerData: os.Getenv(repo_module.EnvPusherExtDoerData),
	}
	hookOptions.OldCommitIDs = make([]string, 0, hookBatchSize)
	hookOptions.NewCommitIDs = make([]string, 0, hookBatchSize)
	hookOptions.RefFullNames = make([]git.RefName, 0, hookBatchSize)

	for {
		// note: pktLineTypeUnknown means pktLineTypeFlush and pktLineTypeData all allowed
		rs, err = readPktLine(ctx, reader, pktLineTypeUnknown)
		if err != nil {
			return err
		}

		if rs.Type == pktLineTypeFlush {
			break
		}
		t := strings.SplitN(string(rs.Data), " ", 3)
		if len(t) != 3 {
			continue
		}
		hookOptions.OldCommitIDs = append(hookOptions.OldCommitIDs, t[0])
		hookOptions.NewCommitIDs = append(hookOptions.NewCommitIDs, t[1])
		hookOptions.RefFullNames = append(hookOptions.RefFullNames, git.RefName(t[2]))
	}

	if hasPushOptions {
		for {
			rs, err = readPktLine(ctx, reader, pktLineTypeUnknown)
			if err != nil {
				return err
			}

			if rs.Type == pktLineTypeFlush {
				break
			}
			hookOptions.GitPushOptions.AddFromKeyValue(string(rs.Data))
		}
	}

	// 3. run hook
	resp, extra := private.HookProcReceive(ctx, repoUser, repoName, hookOptions)
	if extra.HasError() {
		return fail(ctx, extra.UserMsg, "HookProcReceive failed: %v", extra.Error)
	}

	// 4. response result to service
	// # a. OK, but has an alternate reference.  The alternate reference name
	// # and other status can be given in option directives.
	// H: PKT-LINE(ok <ref>)
	// H: PKT-LINE(option refname <refname>)
	// H: PKT-LINE(option old-oid <old-oid>)
	// H: PKT-LINE(option new-oid <new-oid>)
	// H: PKT-LINE(option forced-update)
	// H: ... ...
	// H: flush-pkt
	// # b. NO, I reject it.
	// H: PKT-LINE(ng <ref> <reason>)
	// # c. Fall through, let 'receive-pack' to execute it.
	// H: PKT-LINE(ok <ref>)
	// H: PKT-LINE(option fall-through)

	for _, rs := range resp.Results {
		if len(rs.Err) > 0 {
			err = writeDataPktLine(ctx, os.Stdout, []byte("ng "+rs.OriginalRef.String()+" "+rs.Err))
			if err != nil {
				return err
			}
			continue
		}

		if rs.IsNotMatched {
			err = writeDataPktLine(ctx, os.Stdout, []byte("ok "+rs.OriginalRef.String()))
			if err != nil {
				return err
			}
			err = writeDataPktLine(ctx, os.Stdout, []byte("option fall-through"))
			if err != nil {
				return err
			}
			continue
		}

		err = writeDataPktLine(ctx, os.Stdout, []byte("ok "+rs.OriginalRef))
		if err != nil {
			return err
		}
		err = writeDataPktLine(ctx, os.Stdout, []byte("option refname "+rs.Ref))
		if err != nil {
			return err
		}
		commitID, _ := git.NewIDFromString(rs.OldOID)
		if !commitID.IsZero() {
			err = writeDataPktLine(ctx, os.Stdout, []byte("option old-oid "+rs.OldOID))
			if err != nil {
				return err
			}
		}
		err = writeDataPktLine(ctx, os.Stdout, []byte("option new-oid "+rs.NewOID))
		if err != nil {
			return err
		}
		if rs.IsForcePush {
			err = writeDataPktLine(ctx, os.Stdout, []byte("option forced-update"))
			if err != nil {
				return err
			}
		}
	}
	err = writeFlushPktLine(ctx, os.Stdout)

	if err == nil {
		for _, res := range resp.Results {
			hookPrintResult(res.ShouldShowMessage, res.IsCreatePR, res.HeadBranch, res.URL)
		}
	}

	return err
}

// git PKT-Line api
// pktLineType message type of pkt-line
type pktLineType int64

const (
	// Unknown type
	pktLineTypeUnknown pktLineType = 0
	// flush-pkt "0000"
	pktLineTypeFlush pktLineType = iota
	// data line
	pktLineTypeData
)

// gitPktLine pkt-line api
type gitPktLine struct {
	Type   pktLineType
	Length uint64
	Data   []byte
}

func readPktLine(ctx context.Context, in *bufio.Reader, requestType pktLineType) (*gitPktLine, error) {
	var (
		err error
		r   *gitPktLine
	)

	// read prefix
	lengthBytes := make([]byte, 4)
	for i := range 4 {
		lengthBytes[i], err = in.ReadByte()
		if err != nil {
			return nil, fail(ctx, "Protocol: stdin error", "Pkt-Line: read stdin failed : %v", err)
		}
	}

	r = new(gitPktLine)
	r.Length, err = strconv.ParseUint(string(lengthBytes), 16, 32)
	if err != nil {
		return nil, fail(ctx, "Protocol: format parse error", "Pkt-Line format is wrong :%v", err)
	}

	if r.Length == 0 {
		if requestType == pktLineTypeData {
			return nil, fail(ctx, "Protocol: format data error", "Pkt-Line format is wrong")
		}
		r.Type = pktLineTypeFlush
		return r, nil
	}

	if r.Length <= 4 || r.Length > 65520 || requestType == pktLineTypeFlush {
		return nil, fail(ctx, "Protocol: format length error", "Pkt-Line format is wrong")
	}

	r.Data = make([]byte, r.Length-4)
	for i := range r.Data {
		r.Data[i], err = in.ReadByte()
		if err != nil {
			return nil, fail(ctx, "Protocol: data error", "Pkt-Line: read stdin failed : %v", err)
		}
	}

	r.Type = pktLineTypeData

	return r, nil
}

func writeFlushPktLine(ctx context.Context, out io.Writer) error {
	l, err := out.Write([]byte("0000"))
	if err != nil || l != 4 {
		return fail(ctx, "Protocol: write error", "Pkt-Line response failed: %v", err)
	}
	return nil
}

func writeDataPktLine(ctx context.Context, out io.Writer, data []byte) error {
	hexchar := []byte("0123456789abcdef")
	hex := func(n uint64) byte {
		return hexchar[n&15]
	}

	length := uint64(len(data) + 4)
	tmp := make([]byte, 4)
	tmp[0] = hex(length >> 12)
	tmp[1] = hex(length >> 8)
	tmp[2] = hex(length >> 4)
	tmp[3] = hex(length)

	lr, err := out.Write(tmp)
	if err != nil || lr != 4 {
		return fail(ctx, "Protocol: write error", "Pkt-Line response failed: %v", err)
	}

	lr, err = out.Write(data)
	if err != nil || int(length-4) != lr {
		return fail(ctx, "Protocol: write error", "Pkt-Line response failed: %v", err)
	}

	return nil
}
