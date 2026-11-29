# Design: repository security advisories and private vulnerability reporting

This document describes the scope of repository security advisories and private vulnerability reporting, and the lifecycle of a report up to publication.

## Summary and goals

Gitea has a repository unit, **Security advisories** (`repo.security_advisories`). It covers two jobs:

1. **Intake.** When the repository enables *private vulnerability reporting*, any signed-in user who can read the unit can report a vulnerability privately. A report starts in `triage` and only the maintainers, the reporter and people the maintainers invite can see it.
2. **Coordination and publication.** Maintainers turn a report into a draft advisory, or create a draft directly. They discuss and edit it privately with invited collaborators, then publish it. A published advisory can later be withdrawn.

Goals:

- Keep vulnerability handling inside Gitea, without moving it to email or a confidential issue.
- Keep anything undisclosed out of every surface that is not explicitly authorized: web, API, mail, webhooks and search filters.
- Offer an API shaped like GitHub's repository advisories API so existing tooling needs little change, plus comments and state reasons that GitHub's API lacks or handles differently.

## Scope and non-goals

In scope: the per-repository advisory record with its lifecycle, private reports, private discussion (including confidential comments), invited collaborators (users and teams), an org-level "security team" flag, CVSS 3.1 and 4.0 scoring, CWE IDs, affected packages, credits, labels, duplicate handling, notice-only mails, `repository_advisory` webhooks, audit log entries and a REST API.

The following are **not** included:

| Not included | What the code does instead |
| --- | --- |
| Acting as a CVE Numbering Authority, or requesting CVEs | `cve_id` is a free text field checked against `CVE-YYYY-NNNN…`. There is no equivalent of GitHub's `POST …/cve` endpoint. |
| A global or instance-wide advisory database, or federation | Advisories belong to one repository. The only cross-repository view is `GET /orgs/{org}/security-advisories`, for org owners. There is no `/advisories` endpoint. |
| Dependency scanning or Dependabot-like alerts | Affected packages are metadata typed in by hand. Nothing matches them against dependencies. |
| Temporary private forks | `start_private_fork: true` is rejected with 422. |
| OSV or other export formats | Only the REST JSON format exists. |
| Attachments on reports or comments | Content is Markdown only. |
| Consent for credits | Every credit is reported as `state: "accepted"`. |
| Inbox notifications, activity feed entries, reactions, edit history | Mail, webhooks and the audit log are the only signals. |
| Encryption at rest | Content is stored in plain database columns. |
| Disclosing closed reports | Closed advisories stay private forever. |
| Submission limits such as rate limits, account age or 2FA | None. Reporting depends only on the repository setting, blocks and archive state. |

## Roles and permissions

The unit's only access level is **read**. It cannot be set to write or admin. Read access shows published advisories and lets the user report privately. Access to anything non-public comes from somewhere else: repository admin, an org security team, being invited, or being the reporter.

Two conditions apply to every non-public access. The caller must be an individual user, so bots and Actions tokens only see public data. A public-only token always sees only published and withdrawn advisories.

| Action | Anonymous | Signed-in user (reporter) | Invited collaborator (user or team) | Repo writer (not invited) | Security team member | Repo admin | Site admin |
| --- | --- | --- | --- | --- | --- | --- | --- |
| View published and withdrawn advisories | ✅ ¹ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Report a vulnerability privately | ❌ | ✅ ² | ✅ ² | ✅ ² | ✅ ² | ✅ ² | ✅ ² |
| See non-public advisories and the private discussion | ❌ | own reports only ³ | invited advisories only | ❌ | all in the repo | all | all |
| Write regular comments | ❌ | own reports | ✅ | ❌ | ✅ | ✅ | ✅ |
| Read and write confidential comments | ❌ | ❌ | only if also a repo writer | ❌ | ✅ | ✅ | ✅ |
| Edit content (summary, description, severity or CVSS, CWE, packages) | ❌ | own report while `triage` or `draft` | while `triage` or `draft` | ❌ | while `triage` or `draft` | any state | any state |
| Set CVE ID, credits, labels | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| Invite or remove collaborators | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| Create a draft directly | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| Change state (accept, close, reopen, publish, withdraw) | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| Delete an unpublished advisory | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| Toggle private reporting | ❌ | ❌ | ❌ | ❌ | ❌ | ✅ | ✅ |
| List advisories across an org (API) | ❌ | ❌ | ❌ | ❌ | ❌ | org owners only | ✅ |
| Receives the "new report" mail | – | – | – | – | ✅ | ✅ | only if repo admin |

¹ Only on public repositories with the unit enabled.
² Only when private reporting is enabled, the repository is not archived, and the user is not blocked by the repository owner.
³ The reporter of a duplicate can also get **read-only** access to the original when the admin closing the duplicate chooses "share original". That reporter can read the original but cannot comment on or edit it.

Other rules:

- **Security team** is a checkbox on org teams (`is_security_team`). It takes effect only on repositories the team is assigned to, and only if the team has at least read access to the advisories unit. Members can see and edit, but they cannot change state, credits, labels or collaborators.
- **Repo writers get nothing extra.** Write access to code matters only for confidential comments, and only when the writer is also an invited collaborator.
- **Invitation rules.** An invited user must be able to read the unit and must not be blocked in either direction. On a private repository, an invited team must be assigned to the repository with the unit enabled. Teams must belong to the owning org.
- Comments can be edited only by their author. They can be deleted by their author or a repo admin.

## Lifecycle from report to publication

### States and transitions

```mermaid
stateDiagram-v2
    [*] --> triage: reporter submits a private report (PVR enabled)
    [*] --> draft: repo admin creates an advisory
    triage --> draft: admin accepts
    triage --> closed: admin closes (invalid / duplicate / no reason)
    draft --> published: admin publishes
    draft --> closed: admin closes (invalid / duplicate / no reason)
    closed --> triage: admin reopens (report never accepted)
    closed --> draft: admin reopens (report accepted before)
    published --> withdrawn: admin withdraws
    withdrawn --> [*]
    triage --> [*]: admin deletes
    draft --> [*]: admin deletes
    closed --> [*]: admin deletes
```

- Only repository admins (and site admins) can change state, through the web or `PATCH` on the API.
- The web UI reopens a report that was never accepted to `triage`. The API also allows `closed → draft` for it, which accepts it in one step.
- `published` and `withdrawn` are the **public** states. Published advisories cannot be deleted, only withdrawn. Withdrawing is permanent.
- An advisory cannot be deleted while another advisory points to it as a duplicate.
- A duplicate must point to an advisory in the same repository. That advisory cannot itself be a duplicate, cannot already have duplicates, and cannot be the advisory being closed.
- The "share original" option exists only for duplicates that came in as reports.
- When a report is first accepted, its text at that moment is kept as `report_description`. Maintainers can then rewrite the description, and people who can see the discussion still see the original report.

### Happy path: report to publication

1. **Enable.** A repo admin turns on the unit (on by default for new repositories) and ticks *Allow private vulnerability reporting* (off by default). The API equivalent is `PUT /repos/{owner}/{repo}/private-vulnerability-reporting`. This is audit logged.
2. **Report.** A signed-in user opens *Security → Report a vulnerability*, or calls `POST …/security-advisories/reports`, and submits a summary, a description and optionally severity or a CVSS vector, CWE IDs and affected packages. The new advisory is in `triage` with `is_report = true`, and the reporter is credited automatically as `reporter`. Reporters cannot set a CVE ID, labels or credits.
   - Mail "new private vulnerability report" goes to repo admins and security team members.
   - The `repository_advisory` webhook (action `reported`) fires only on hooks that ticked *Private Vulnerability Reports*. "All events" hooks do not get it. The payload contains the full report, and the sender is the ghost user.
   - Audit: report.
3. **Triage.** Admins, the security team and the reporter discuss the report. Admins can invite users or teams. Each invite sends an "invitation" mail and adds an audit entry. Confidential comments are hidden from the reporter.
   - Mail per comment goes to participants (reporter and invited users and team members) plus admins and the security team. Each recipient's access is checked again at send time, and confidential comments are mailed only to people who can read them.
4. **Accept.** An admin moves the report `triage → draft`. The original report text is frozen.
   - Mail "report accepted" goes to participants.
   - Audit: state change.
5. **Prepare.** Admins, the security team and invited collaborators edit the draft: description, CVSS, CWE IDs and packages. Admins set the CVE ID, credits and labels. The reporter can still edit while the advisory is a draft. Concurrent edits are caught by an optimistic content version.
6. **Publish.** An admin moves `draft → published`, which records the publisher and publication time. Publishing requires a severity (set directly or derived from a CVSS vector) and at least one affected package with a name.
   - Mail "advisory published" goes to participants and credited users.
   - The `repository_advisory` webhook (action `published`) fires on hooks with *Security Advisories* or "all events".
   - Audit: state change.
   - The advisory becomes visible to everyone who can read the unit, with the limits described under confidentiality guarantees.

### Other branches

- **Close as invalid, or with no reason** (`triage` or `draft → closed`): mail "closed" goes to participants. The advisory stays private.
- **Close as duplicate:** same as above, plus a link to the original. With "share original", the duplicate's reporter becomes a read-only follower of the original and gets an invitation mail. Without it, the reporter sees only the original's identifier, state, severity and age. Reopening the duplicate, or deleting it, removes the read-only access unless another duplicate from the same reporter still shares that original. The removal is audit logged.
- **Reopen** (`closed → triage` or `closed → draft`): mail "reopened" goes to participants.
- **Withdraw** (`published → withdrawn`): mail "withdrawn" goes to participants and credited users. The webhook fires with action `withdrawn`. The advisory stays public and shows its withdrawn date.
- **Delete** (unpublished only): removes the advisory and all its comments, collaborators, credits, packages and labels. Audit: delete.

Mail is **notice-only** in every case. The body names the actor and links to the advisory. Until the advisory is public, the subject shows only `[owner/repo] … #N` and never the summary. All mails about one advisory are threaded together. The person who triggered the action never gets a mail. State-change mails other than "new report" go to participants only, plus credited users when publishing or withdrawing. Admins and the security team who are not invited do not get them.

## Data model

All tables are created in migration 376.

| Table | Purpose and key fields |
| --- | --- |
| `security_advisory` | One row per report or advisory. `repo_id`; `identifier` (unique per repo); `index` (per-repo number `#N`, used in mail subjects); `state` (1 triage, 2 draft, 3 published, 4 closed, 5 withdrawn); `is_report`; `reporter_id`; `publisher_id`; `summary` (≤1024); `description`; `report_description` (frozen original report, never public); `cve_id`; `severity` (0 unknown to 4 critical); `cvss_vector` plus `cvss_score_tenths`, where severity is derived from the vector when one is set; `cwe_ids` (JSON); `close_reason` (invalid or duplicate); `duplicate_of_id`; `share_original`; `content_version` (optimistic lock); created, updated, published, closed and withdrawn timestamps. |
| `security_advisory_index` | Per-repository counter for `index`. |
| `security_advisory_vulnerability` | Affected packages: `ecosystem` (GitHub's list: actions, composer, erlang, go, maven, npm, nuget, other, pip, pub, rubygems, rust, swift), `package_name`, `vulnerable_version_range`, `patched_versions` (free-text strings), `vulnerable_functions` (JSON). |
| `security_advisory_credit` | `user_id` and `type` (analyst, finder, reporter, coordinator, remediation_developer, remediation_reviewer, remediation_verifier, tool, sponsor, other). |
| `security_advisory_collaborator` | Either `user_id` or `team_id`, plus `read_only` (only used for followers of a shared original). |
| `security_advisory_label` | Links to existing repository and org issue labels. Exclusive label scopes are enforced. |
| `security_advisory_comment` | `poster_id`, `content`, `is_confidential`. |
| `team.is_security_team` | New boolean column on org teams. |
| repo unit config | `{"PrivateVulnerabilityReporting": bool}` on the unit row. |

**Identifiers** look like `GTSA-xxxx-xxxx-xxxx`. That is the prefix plus 12 random characters from GitHub's identifier alphabet (`23456789cfghjmpqrvwx`), stored in lowercase so lookups ignore case on every database. Identifiers are unique per repository only. URLs use the identifier, and mails and the per-repository counter use `#N`.

**Migration effects on existing installs.** The unit is turned on for every existing repository that is not a fork or mirror, unless `DEFAULT_REPO_UNITS` is set and leaves it out. Teams that already have code access get read access to the new unit. Private reporting stays off everywhere until an admin enables it.

**Cleanup.** Deleting a repository deletes its advisories. Transferring a repository drops team collaborators and the old org's labels. Removing a team from a private repository drops that team's invitations. A user who loses read access to the advisories (removed as collaborator, from a team or the org, or by a transfer) loses their invitations, so regaining access later does not restore draft access. Blocking a user drops invitations between the two parties. Deleting a user drops their invitations and credits, and drops their comments under the same rules as issue comments. `gitea doctor` checks for orphaned rows.

## Surfaces

**Web**

- A *Security* tab in the repository header. `/{owner}/{repo}/security` redirects to `/security/advisories`.
- `/security/advisories`: a list with state tabs (published and withdrawn are combined into one public tab), keyword search, severity, label and close-reason filters. It shows only what the viewer is allowed to see.
- `/security/advisories/report`: the private report form. `/security/advisories/new`: the admin create form. Both forms include a CVSS 3.1 and 4.0 calculator with a server-side preview.
- `/security/advisories/{id}`: the advisory page. It shows the description, the frozen original report, comments (confidential ones marked), and a sidebar with severity, CVSS metrics, CWE IDs, packages, credits, labels and collaborators. It also has an accept or publish box, and close, reopen, withdraw and delete actions. `/security/advisories/{id}/edit`: the edit form.
- Repository settings: *Enable Repository Security Advisories*, with a nested *Allow private vulnerability reporting* checkbox.
- Org team settings: a *Security team* checkbox, plus the usual per-unit permission for *Security advisories* (none or read).
- Webhook settings: two separate events, *Security Advisories* (published and withdrawn) and *Private Vulnerability Reports* (reported, never part of "all events").

**REST API** (`/api/v1`)

| Endpoint | Notes |
| --- | --- |
| `GET /repos/{o}/{r}/security-advisories` | Filters: `state`, `q`, `severity`, `ecosystem`, `cwe`, `close_reason`, `labels`, `sort`, `direction`, `page`, `limit` |
| `POST /repos/{o}/{r}/security-advisories` | Create a draft (admin only) |
| `POST /repos/{o}/{r}/security-advisories/reports` | Private report |
| `GET`, `PATCH /repos/{o}/{r}/security-advisories/{gtsa_id}` | `PATCH` also changes state, close reason, duplicate, share-original and collaborators |
| `GET`, `POST /repos/{o}/{r}/security-advisories/{gtsa_id}/comments` | `GET` supports `since`. `POST` takes `body` and `is_confidential` |
| `GET`, `PATCH`, `DELETE /repos/{o}/{r}/security-advisories/{gtsa_id}/comments/{comment_id}` | |
| `GET`, `PUT`, `DELETE /repos/{o}/{r}/private-vulnerability-reporting` | `GET` returns `{"enabled": bool}` |
| `GET /orgs/{org}/security-advisories` | Org owners and site admins |
| Repository: `has_security_advisories`. Team: `is_security_team` | Read and write via the existing endpoints |

**Configuration.** There is no new settings section. `repo.security_advisories` is accepted in `DISABLED_REPO_UNITS`, `DEFAULT_REPO_UNITS` and `DEFAULT_TEMPLATE_REPO_UNITS`. It is on by default for new non-fork, non-mirror repositories. Disabling the unit, for one repository or globally, hides every advisory page and API endpoint but keeps the data.

### Where Gitea follows or deviates from GitHub

| Area | GitHub | Gitea |
| --- | --- | --- |
| States | triage, draft, published, closed, withdrawn | Same |
| Withdrawing | `withdrawn` cannot be set through `PATCH`. GitHub sets it. | Repo admins can withdraw themselves (`state: withdrawn`). It is permanent. |
| Reopen to triage | Not documented | `closed → triage` for reports that were never accepted |
| Close reason or duplicate | Not in the API | `close_reason`, `duplicate_of`, `share_original` |
| ID field | `ghsa_id` | `gtsa_id`, plus `identifiers[{type:"GTSA"}]` |
| List pagination | `before`, `after`, `per_page` cursors | `page` and `limit` (Gitea standard) |
| Response fields | includes `cwes`, `private_fork`, `node_id` | Not present. Adds `labels`, `close_reason`, `duplicate_of`, and keeps the older `cvss` field next to `cvss_severities` |
| Create and report bodies | `vulnerabilities` required on create; `severity` or `cvss_vector_string`; `start_private_fork` | `vulnerabilities` optional. Same exclusive severity or vector rule. `start_private_fork: true` returns 422 |
| CVE request, temporary forks | `POST …/cve`, `POST …/forks` | Absent |
| Comments API | List, create, get, update. No delete and no internal flag in the REST schema | Adds `DELETE` and `is_confidential` |
| Credits | `pending`, `accepted`, `declined` | Always `accepted`, with no consent step |
| Org list | Org owners and security managers | Org owners only |
| Security manager role | Org-wide role | Per-team flag, scoped to the team's repositories. Can see and edit but cannot manage. |
| Ecosystems | Fixed list | Same list |
| Webhook `repository_advisory` | Actions `published`, `reported` | Adds `withdrawn`. `reported` requires an explicit opt-in. |

GitLab has no counterpart for private reporting or repository advisories. Its Vulnerability Report covers scanner findings, and incoming reports are usually handled as confidential issues. Gitea does not reuse confidential issues, which is one of the open questions below.

## Confidentiality guarantees

- **Non-public advisories** (`triage`, `draft`, `closed`) return 404 in the web UI and the API to anyone without access. List queries, state counts, duplicate pickers and the org list apply the same visibility rule in SQL. Filtering by label applies only to advisories whose private details the viewer can see.
- **After publication**, the public sees the summary, description, severity and CVSS, CWE IDs, packages, CVE ID, credits (excluding users the viewer cannot see), publisher and dates. These stay private **permanently**: the reporter (`author`), the frozen original report, all comments, collaborators, labels and the `submission` status.
- **Confidential comments** are shown only to repo admins, security team members, and invited collaborators who also have write access to code. That holds in the page, the API and mail. The reporter never sees them.
- **Duplicates:** a reporter only learns the original's metadata, unless an admin shares the original read-only.
- **Mail** never carries advisory content, and the subject shows no summary until the advisory is public. Every recipient's permission is checked again when the mail is sent.
- **Webhooks:** report payloads, which contain the full undisclosed content, go only to hooks that opt in explicitly. Chat-style formatters (Slack, Discord and others) show only the identifier link, and the sender is the ghost user.
- **Tokens:** public-only tokens and non-individual users (bots, Actions) never see non-public data. Org-level listing rejects public-only tokens.
- **What this does not protect:** content is plaintext in the database, so database admins and backups can read it. Site admins can see everything. Invited users and teams keep access after publication until someone removes them or they lose access to the repository.

## Open questions

1. **One record or two?** A report and its advisory are the same record. The report text is frozen on accept but otherwise turns into the advisory. Should intake (the report) be separate from publication (the advisory), so that a closed report can be disclosed, or so that a canonical advisory hosted elsewhere can be linked?
2. **Security team powers.** Members can see and edit but cannot accept, close, publish, credit or invite. GitHub's security managers can manage advisories. Should the security team be able to manage?
3. **Repo writers** get no access unless invited. Is that the right default for small projects, where maintainers often have write access but not admin?
4. **Hard delete** of unpublished advisories, including the report and its discussion, against close-only with a permanent record.
5. **Editing after publication.** Admins can change a published or withdrawn advisory with no changelog or history.
6. **Self-service, permanent withdrawal.** GitHub does not allow it. Should withdrawal be reversible, or need a reason?
7. **Credits without consent.** Users can be credited publicly without opting in, and the reporter is always credited. Should credits have pending and accepted states, as on GitHub?
8. **Webhook report payloads** carry the full undisclosed details to external URLs, while mail is deliberately notice-only. Is opt-in enough, or should the payload also be notice-only?
9. **Existing installs.** The migration turns the unit on for every existing non-fork, non-mirror repository. Should it start off and be opt-in?
10. **API naming.** `gtsa_id` and page-based pagination mean GitHub clients will not work unchanged. Should the docs claim "compatible", or "modelled on"?
11. **Notification reach.** Admins and the security team get mail for new reports and comments, but not for accept, close, publish or withdraw unless they are invited. Site admins who are not repo admins get no mail at all.
12. **Encryption at rest** for report content is not done. Is it a requirement, or a follow-up?
