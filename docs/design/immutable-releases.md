# Immutable releases

A published immutable release keeps its tag, target, draft state and uploaded assets, and its tag name is never reused in its repository. It follows github.com where tested, except that GitHub keeps the names reserved after the repository is deleted.

## Setup

- Enabled per repository in the Releases settings, or with `immutable_releases` in the API.
- Pull mirrors cannot enable it.
- Disabling stops new locks and keeps existing ones.
- Removing the Releases unit resets the setting, not the locks.

## Locking

- A release locks when published. A release published before enabling locks the next time it is saved as published.
- A tag push does not publish a draft while enabled.
- Title, notes, prerelease and latest stay editable.

## Tag names

- The tag of an immutable release cannot be moved or deleted.
- After the release is deleted, its tag can be deleted. The name never becomes a release again and cannot be recreated as a tag.
- A reserved name cannot be created as a branch or as `refs/<name>` either, because short refs like `@v1` resolve to those too.
- Renames and transfers keep the reservations.

## Storage

- `release.is_immutable`, set only by `LockRelease`, marks a locked release and stays on its tag row after the release is deleted.
- `immutable_tag` holds one row per repository and reserved name. It is written in the transaction that locks the release, outlives the release, its tag and the Releases unit, and is deleted with the repository.

## Not covered

- Site admins, direct database or disk access, and `app.ini`.
- Deleting a repository frees its names. A new repository at an old path, after a deletion, rename, transfer or freed owner name, starts without reservations.
- A write that passed its checks just before a release locks can still change it.
- Retrying a failed migration replaces its git data, including tags of immutable releases published in the meantime.
- A branch created before its name was reserved wins in legacy short-name URLs (`/raw/<name>`, `/src/<name>`) and the API `raw` endpoint's `ref`, and in all short refs once the tag is deleted. The `raw` endpoint then falls back to the default branch.
- On case- or normalization-insensitive filesystems, `refs/tags/V1` or `refs/TAGS/v1` share the ref file of `refs/tags/v1`, so pushing them can change or delete an immutable tag.
- Release attestations.
