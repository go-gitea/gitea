# Immutable releases

A published immutable release never changes its tag, target, draft state or assets. Its tag name stays reserved in its repository, at its path and wherever renames and transfers redirect that path. This holds against anyone with write or admin access to the repository or its owner. Behavior follows github.com where tested, except that GitHub does not carry reservations along renames and transfers.

## Data

- `release.is_immutable` is only set by `LockRelease`. On an `is_tag` row it marks the tag of a deleted immutable release.
- `immutable_tag` permanently claims an exact tag name for a `repo_id` and a lowercased path.
- The Releases unit config `ImmutableReleases` enables it, `immutable_releases` in the API. Pull mirrors cannot enable it. Removing the Releases unit resets it.

## Locking

- A release locks when published, whether new, from a draft or from a tag, and on any edit once published.
- A tag push does not publish a draft while enabled.
- Disabling keeps existing locks and claims.
- Title, notes, prerelease and latest stay editable.

## Tags

- The tag of an existing immutable release cannot be moved or deleted. Once the release is deleted, the tag can be deleted but never becomes a release again.
- A claimed name cannot be created again by the claiming repository or at a claimed path.
- Rename and transfer copy the claims of the repository and its old path to the new path, owner rename copies all claims under the old name.
- A repository cannot arrive at a path claiming one of its tag names, a pull mirror not at a path with any claim.
- Case- or normalization-insensitive filesystems can map other ref names onto a claimed tag's loose ref file. Pushes, tag writes and arrivals are checked by creating the smaller of the written and claimed ref path sets in a scratch directory under the repository root and looking up the other.

## Accepted bypasses

- Site admins, direct database or disk access and `app.ini` are out of scope.
- Checks are not serialized with publication, so a write that passed its check can still change a release that locks meanwhile.
- A migration rejected for a claimed name stays in its migrating state, and the API still serves its git content.
- A branch named like a claimed tag wins in legacy short-name URLs (`/raw/<name>`, `/src/<name>`) and the API `raw` endpoint's `ref`.
- No release attestations.
