# Immutable releases

A published immutable release keeps its tag, target, draft state and assets, and its tag name is never reused in its repository. Follows github.com, except that deleting the repository frees its names.

## Setup

- Per repository, in the Releases settings or via `immutable_releases` in the API. Not for pull mirrors.
- Disabling stops new locks, existing ones stay.
- Removing the Releases unit resets the setting, not the locks.

## Locking

- Releases lock when published. Older releases lock when next saved as published.
- A tag push does not publish a draft.
- Title, notes, prerelease and latest stay editable.

## Tag names

- The tag cannot be moved or deleted while the release exists.
- Once the release is deleted, the tag can be deleted, but the name can never be a release or tag again.
- Reserved names are also rejected as branches, `refs/<name>` and `refs/remotes/<name>`, since short refs like `@v1` resolve to them.
- Renames and transfers keep reservations.

## Storage

- `release.is_immutable` marks a locked release, set only by `LockRelease`, and stays on the tag row after release deletion.
- `immutable_tag` has one row per repository and reserved name, written in the locking transaction and deleted only with the repository.

## Not covered

- Site admins, direct database or disk access, and `app.ini`.
- A new repository at an old path starts without reservations.
- Writes that passed their checks just before a release locks.
- Retrying a failed migration replaces its git data, including immutable tags.
- A branch created before its name was reserved wins in legacy short-name URLs (`/raw/<name>`, `/src/<name>`), the API `raw` endpoint's `ref`, and all short refs once the tag is deleted.
- On case- or normalization-insensitive filesystems, `refs/tags/V1` or `refs/TAGS/v1` share the ref file of `refs/tags/v1` and can change or delete it.
- On case-insensitive database collations, `V1` gets no release or tag row while `v1` has one, and a reservation of `v1` also covers `V1`.
- Release attestations.
