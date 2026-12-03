# Design: private vulnerability reports

## Problem

A vulnerability report and a security advisory are two different objects.

- A **report** is what a researcher sends in. It is private, technical and often contains a proof of concept. It needs triage, a discussion with the reporter and a verdict.
- An **advisory** is what a project publishes. It has a summary, affected versions and mitigations, and no proof of concept. Many projects write it themselves and host it somewhere else.

Projects already keep the two apart. curl takes reports privately and publishes its own advisories on curl.se. Gitea asks for reports privately (see `SECURITY.md`) and publishes its advisories on https://about.gitea.com/security. A tool that makes maintainers rewrite the incoming report until it becomes the advisory loses the original report and confuses both jobs.

This feature covers the report only. A report is never turned into an advisory. It can link to the advisory wherever that lives, and a closed report can be disclosed as itself.

## Scope

The **Security reports** unit (`repo.security_reports`) adds:

- A Security page at `/{owner}/{repo}/security` with the project's policy in Markdown and a "Report a vulnerability" button.
- Reports from signed-in individual users: title, Markdown body and an optional suggested severity. The body never changes after submission. Additions go into comments.
- A per-repository number `#N` for URLs and a UUID for the API.
- Triage states with the verdict as the closed state, and reopening.
- An append-only timeline. Comments and every metadata change are rows. Nothing is edited or deleted.
- Internal comments that only triagers see.
- Invited guests per report.
- Duplicates within the same repository.
- Labels, reusing the repository's and organization's issue labels. Tags such as "ai-slop" need no new code. The tradeoff is that reports depend on issue labels and label counts do not include reports.
- Minimal disclosure of closed reports of any verdict, and undisclosure.
- An optional `advisory_url` on each report.
- Submission limits: minimum account age and maximum open reports per reporter, both off by default.
- Notice-only mail and webhooks, a REST API including comments and the timeline, and audit log entries.

The unit is opt-in. It is not a default unit for new repositories, and existing repositories do not get it.

| Deferred | Target |
| --- | --- |
| Full or limited disclosure, disclosure requests and approval, redaction, public summary, "disclose all closed reports" setting, public archive | PR 2 |
| Attachments on reports and comments. Until then, reports are Markdown only and a proof of concept goes inline or behind a link | PR 3 |
| Retesting state, auto-close of idle "needs more info" reports, 2FA and trusted-reporter gating, report count on the Security tab, quote reply | PR 4 |
| Advisories: CVSS, CWE, CVE, credits, affected versions, changelog, export | PR 5 |
| Organization security overview, read access log, `regression_of` links, metrics, bot identity, opt-in mail with content | Later |

## Permissions

The unit uses the normal repository unit permissions. There is no special case for it in teams, collaborators or webhooks.

| Unit mode | What it allows |
| --- | --- |
| none | No Security tab. |
| read | See the policy. Report a vulnerability. See your own reports, reports you are a guest on, and disclosed reports. Comment on your own reports and reports you are a guest on. Close your own report as not applicable while it is new or needs more info. |
| write (triager) | See every report of the repository. Read and write internal comments. Change state, title, severity, labels, duplicate and `advisory_url`. Invite and remove guests. Disclose and undisclose. |
| admin | Enable the unit and edit the policy and submission limits in the repository settings. |

Consequences of using plain unit permissions:

- **A collaborator added directly with write access is a triager.** Direct collaborators get the same mode on every unit, so they see every report. Use an organization team with per-unit modes to give someone write on code without access to reports.
- Repository admins, organization owners, admin teams and site admins are triagers.
- A security team is an organization team with write on Security reports. With "all repositories" set, it covers every repository of the organization.
- Teams with per-unit modes get no access to the new unit until an organization owner sets one.
- On a public repository everyone has read. Anonymous users see disclosed reports only and cannot report.
- Actions tokens never get the unit, so they never triage. Only individual users can report, so bots and Actions cannot.
- A guest must already have read on the unit. Losing read on the unit removes access to every report, including ones the user reported or was invited to.

## Lifecycle

### States

Open states: `new`, `needs_more_info`, `triaged`. Closed states are the verdict: `resolved`, `informative`, `not_applicable`, `duplicate`, `spam`.

```mermaid
stateDiagram-v2
  [*] --> new: submitted
  new --> needs_more_info: triager asks
  needs_more_info --> new: triager after reply
  new --> triaged: triager validates
  needs_more_info --> triaged: triager validates
  triaged --> resolved: fix released
  new --> informative
  new --> not_applicable: triager or reporter
  new --> duplicate
  new --> spam
  needs_more_info --> informative
  needs_more_info --> not_applicable: triager or reporter
  needs_more_info --> duplicate
  needs_more_info --> spam
  triaged --> informative
  triaged --> not_applicable
  triaged --> duplicate
  resolved --> triaged: reopen
  informative --> new: reopen
  informative --> triaged: reopen
  not_applicable --> new: reopen
  not_applicable --> triaged: reopen
  duplicate --> new: reopen
  duplicate --> triaged: reopen
  spam --> new: reopen
  spam --> triaged: reopen
```

| From | To | Who |
| --- | --- | --- |
| `new` | `needs_more_info`, `triaged`, `informative`, `not_applicable`, `duplicate`, `spam` | triager |
| `new` | `not_applicable` | reporter |
| `needs_more_info` | `new`, `triaged`, `informative`, `not_applicable`, `duplicate`, `spam` | triager |
| `needs_more_info` | `not_applicable` | reporter |
| `triaged` | `resolved`, `informative`, `not_applicable`, `duplicate` | triager |
| `resolved` | `triaged` | triager |
| `informative`, `not_applicable`, `duplicate`, `spam` | `new`, `triaged` | triager |

Rules:

- Every state change adds one timeline row with the old and new state.
- Closing records who closed the report and when. Reopening clears both.
- A report the reporter closed is shown as closed by the reporter, so it is never mistaken for a triager's verdict.
- Nothing changes state automatically. A reporter's reply does not move a report out of `needs_more_info`, a triager does.
- Reports are never deleted. Spam stays a closed record.
- A change fails with a conflict if someone else changed the state or the disclosure in the meantime.
- Setting the state a report already has changes nothing.

### Duplicates

A report can be closed as `duplicate` only together with its original. The original must:

- be in the same repository,
- be reported before the duplicate,
- not be a duplicate itself,
- not have been closed by its reporter.

A report that already has duplicates cannot become a duplicate, and its reporter can no longer close it. Reopening a duplicate clears the link. The reporter of a duplicate sees only the original's number, state and report date, not its content.

### Disclosure

Disclosure is separate from the state. A triager can disclose a closed report of any verdict. Everyone who can read the unit then sees its title, body, verdict and public timeline. Internal comments, labels and guests are never disclosed.

A triager can undisclose a report to recover from a mistake, unlike HackerOne where disclosure is final. The content may already have been read. A disclosed report must be undisclosed before it can be reopened. Both actions are on the timeline and in the audit log. A reporter who wants disclosure asks for it in a comment.

### Happy path

1. **Enable.** A repository admin enables Security reports and writes the policy.
2. **Report.** A user with read on the unit opens Security, Report a vulnerability, and submits a title, a body and optionally a severity. The report is `new`. Triagers get a notice mail.
3. **Ask for details.** A triager moves the report to `needs_more_info` and asks in a comment. The reporter answers in a comment. The triager moves it back to `new`.
4. **Triage.** A triager sets the severity and labels, may invite a guest such as a downstream maintainer, and moves the report to `triaged`. Triagers discuss the fix in internal comments.
5. **Fix.** The team fixes the vulnerability where its code lives, for example in a private repository, and releases the fix.
6. **Resolve.** A triager closes the report as `resolved`.
7. **Disclose (optional).** A triager discloses the report, so readers see it as it was submitted, with its verdict and public discussion.
8. **Link the advisory.** The maintainers publish their advisory wherever it lives (for Gitea itself, https://about.gitea.com/security) and set the report's `advisory_url` to it.

The report keeps its original title and body throughout. A triager may correct the title, which is logged, but the body never changes.

## Data model

| Table | Content |
| --- | --- |
| `security_report` | `uuid` (unique), `repo_id` and `index` (unique together), `reporter_id`, `title` (up to 255 characters), `content` (immutable), `severity` (unset, low, medium, high or critical), `state`, `duplicate_of_id`, `closer_id`, `advisory_url` (up to 1024 characters), `disclosed_unix` (0 means private), `closed_unix`, `created_unix`, `updated_unix` |
| `security_report_index` | Next `#N` per repository |
| `security_report_activity` | The append-only timeline: `report_id`, `poster_id`, `type`, `is_internal`, `content` (comments only), `old_value`, `new_value`, `ref_id` (label, guest or original report), `created_unix` |
| `security_report_guest` | `report_id`, `user_id` (unique together), `doer_id`, `created_unix` |
| `security_report_label` | `report_id`, `label_id`, pointing to repository or organization issue labels |

Timeline types: comment, state changed, title changed, severity changed, label added, label removed, guest added, guest removed, disclosed, undisclosed, advisory URL changed.

The unit settings hold the policy, the minimum account age in days and the maximum number of open reports per reporter. A limit of 0 is off.

Cleanup:

- Deleting a repository deletes its reports with their timelines, guests and labels.
- Deleting a label removes it from reports.
- Transferring a repository removes the previous owner's organization labels from its reports.
- As on issues, the timeline no longer shows deleted labels or the previous owner's labels.
- Blocking a user removes them as a guest from the blocker's reports and from reports in the blocker's repositories, in both directions. Each removal is on the timeline and in the audit log.
- Deleting a user removes their guest entries.
- Doctor checks for reports without a repository and timeline rows without a report.

## Surfaces

### Web

- `/{owner}/{repo}/security`: the policy, the "Report a vulnerability" button and a link to the reports.
- `/{owner}/{repo}/security/reports`: Open, Closed and Disclosed tabs, keyword search, state filter, and a label filter for triagers.
- `/{owner}/{repo}/security/reports/new`: title, body and optional severity. A submission limit shows its error inline.
- `/{owner}/{repo}/security/reports/{index}`: the body, the timeline, the comment form ("Internal" for triagers), and a sidebar with state, severity, labels, guests, duplicate, advisory link, disclosure and reporter. Close asks for the verdict and, for duplicates, the original.
- Repository settings: the unit, its policy and its submission limits. Enabling, disabling and limit changes are audit logged.

### API

All routes are under `/api/v1/repos/{owner}/{repo}/security/reports` with the `repository` token scope. A public-only token sees disclosed reports only.

| Endpoint | Who | Notes |
| --- | --- | --- |
| `GET /` | read | Reports the caller can see, without labels and guests. Filters: `state` (open, closed, all or one state, default open, or all with `disclosed=true`), `q`, `labels` (triagers), `disclosed`, `page`, `limit`. `q` searches the title, and the body only for triagers. |
| `POST /` | read | `{title, content, severity?}` |
| `GET /{index}` | participant, or anyone with read if disclosed | Labels and guests only for triagers. The original of a duplicate is reduced to number, state and report date. |
| `PATCH /{index}` | triager, or the reporter for `{state: "not_applicable"}` | `{title?, severity?, state?, duplicate_of?, advisory_url?}`. There is no `content`. |
| `GET /{index}/activities?since=` | participant, or anyone with read if disclosed | Internal and label rows only for triagers, guest rows only for participants |
| `POST /{index}/comments` | participant | `{body, internal?}`, `internal` only for triagers |
| `GET /{index}/guests`, `PUT` and `DELETE /{index}/guests/{username}` | read for participants, change for triagers | |
| `GET`, `POST`, `PUT`, `DELETE /{index}/labels[/{id}]` | triager | Same shapes as the issue label endpoints |
| `PUT` and `DELETE /{index}/disclosure` | triager | Closed reports only |

The repository API gets `has_security_reports` in GET and PATCH.

A report the caller cannot see returns 404, the same as a report that does not exist.

### Webhooks

One event, `security_report`, part of "all events", with the actions `created`, `state_changed`, `commented`, `disclosed` and `undisclosed`.

The payload is a notice: `{action, report{uuid, number, state, severity, html_url, url}, from_state?, activity_id?, repository, sender}`. It contains no title, body or comment text. Internal comments do not fire the event. For actions by the reporter or a guest, `sender` is left out so their identity does not reach chat channels. This differs from other events, which always have `sender`. Chat integrations post a single line: "[owner/repo] Security report #N: action".

There is no Actions workflow trigger for this event.

### Mail

Mails are notices. The subject is `[owner/repo] Security report #N`, and the body names the actor and links to the report. No report content is sent.

- A new report goes to the repository's triagers.
- Comments and state changes go to the reporter, guests and triagers who took part.
- Internal comments go to triagers only.
- Each recipient's access is checked again when the mail is sent.

## Confidentiality guarantees

- One rule decides who sees a report, and the web, API, mail and webhooks all use it. A triager sees every report of the repository. A user with read sees reports where they are the reporter or a guest, and disclosed reports. Anyone else sees nothing.
- Reports a user cannot see are indistinguishable from reports that do not exist.
- Internal comments are never shown to non-triagers: not on the page, in the API, in mail or in webhooks. Disclosure does not reveal them.
- Search does not leak content: only triagers search the body and filter by label.
- Mail and webhooks carry no report text, and mail recipients are checked again at send time.
- The report body cannot be edited. Comments cannot be edited or deleted. Every metadata change is on the timeline.
- Guests are shown to participants only, also on disclosed reports.
- Inviting and removing guests, disclosure, undisclosure, enabling or disabling the unit and changing its limits are in the audit log.
- Removing read on the unit removes access. Blocking removes guest entries between the two users. A user blocked by the repository owner cannot report, and a non-triager blocked by the owner or the reporter cannot comment or be invited.
- Content is stored in plain database columns, like issues. There is no encryption at rest.

## Advisories later

Advisories will be a separate object with their own unit and lifecycle, written by maintainers.

- An advisory links to any number of reports, and a report can be linked from any number of advisories.
- Nothing is copied between them. "New advisory from report" only pre-fills the link.
- Reports keep `advisory_url` for projects whose advisory lives outside Gitea, which stays valid after Gitea advisories exist.

## Open questions

- Is intake the right first part to get right, before advisories and full disclosure?
