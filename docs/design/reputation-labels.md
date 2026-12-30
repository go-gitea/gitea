# Reputation labels

Reputation labels are administrator-managed labels for repositories and
organizations, such as "official" or "verified". They let an instance mark
content it trusts or endorses. An instance that defines none is unaffected.

## Definitions and assignment

- Labels share the `badge` table with user badges: a unique slug, a
  description, and an optional image URL.
- Site administrators manage labels and assignments under Site Administration
  → Badges. Assignment is manual; there is no automatic or rule-based
  assignment.
- Assignments live in one mapping table per entity kind: `user_badge`,
  `repo_badge` and `org_badge`, each with a unique constraint on the
  entity/badge pair. Deleting a label removes all of its assignments, and
  deleting a repository or organization removes its assignments.

## Display

- Repository labels are shown next to the repository name in repository
  lists, in the repository page header, and on the forks page.
- Organization labels are shown on organization pages and in the
  organization Explore list.
- Labels render as plain text labels, like the existing "private" or
  "archived" markers. Images are only used for user badges; repository and
  organization labels always render their slug.
- Selecting a label opens the matching Explore page filtered to entities
  with that label. The filter is the `badge` query parameter, e.g.
  `/explore/repos?badge=official`.

## Permissions and visibility

Only site administrators can manage labels and assignments. Labels are
visible to anyone who can see the repository or organization; there is no
separate visibility configuration.
