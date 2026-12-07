# Merge queue landings

A branch rule that requires a merge queue can keep tested groups across version bumps
and add a version commit and tags to each landing.

## Test-neutral files

List files whose changes need no testing, such as `package.json;**/package.json`, under
**Test-neutral file patterns**. Patterns are case-sensitive and cannot use `[...]`.

A push to the branch that only changes these files no longer sends the queue's groups
back to be tested. When such a group lands, the queue rebuilds it on the current
branch head and lands it if the result differs from the tested group only in these
files and changes no protected file. Otherwise the group is built and tested again. A
pull request that no longer merges cleanly onto the branch head leaves the queue.

## Landing workflow

Name a workflow file on the branch under **Landing workflow**, such as `version.yml`.
It needs test-neutral file patterns. Before each group lands, the queue runs that
workflow, read from the branch head and never from the group, on:

```yaml
on:
  merge_group:
    types: [landing_requested]
```

The run's commit is the one about to land, `merge_group.head_sha`.
`merge_group.base_sha` is the branch head it lands on, and `merge_group.landing_id`
identifies the landing. The run posts no commit statuses.

The workflow submits its result with its own token, which needs `contents: write`:

```sh
curl -X POST -H "Authorization: token $GITEA_TOKEN" -H 'Content-Type: application/json' \
  "$GITEA_API_URL/repos/$OWNER/$REPO/merge-queue-landings/$LANDING_ID" \
  -d '{"message": "ci: version commit", "files": [{"path": "package.json", "content": "..."}],
       "tags": [{"name": "v1.2.3", "message": "Release notes"}]}'
```

or `{"skip": true}` to land the group as is. A landing commit changes at most 100 files of
up to 1 MiB each, which must already exist and match the test-neutral file patterns.
Tags, at most 100, must match **Landing tag patterns** and not exist yet; a tag without
a message is lightweight. Landing tags bypass tag protection, since the tag patterns
already limit them. Gitea writes the commit, signed with the server key when one is
configured, and pushes it with the group and the tags in one atomic push once the run
succeeds. A branch that requires signed commits on a server without a signing key
lands without landing commits. Only the run of the current attempt or a repository
administrator can submit, once per attempt; repeating the same result succeeds.

The workflow runs code from the group with the token. Run untrusted steps in a job
with read-only permissions and submit their output from a separate job.

If the workflow run does not submit a result and finish successfully within **Landing
workflow timeout**, or its commit or tags are rejected, the queue asks again. After three attempts the
group lands without a landing commit, and each landed pull request gets a comment
explaining why.

## Back-merges

List branches of the repository whose pull requests carry changes already reviewed elsewhere, such as `backmerge/**`
for merges from a release branch, under **Back-merge branch patterns**. Their pull requests land through the queue with
a merge commit whatever the queue's merge method, so the branch keeps the ancestry the next back-merge needs, and
need no reviews. A stack whose bottom pull request comes from such a branch lands with the queue's merge method. The
queue tests them like any other pull request. Protect these branches so only trusted users can push to them or merge
pull requests into them.
