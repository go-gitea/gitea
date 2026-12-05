# Immutable releases

A published immutable release never changes its tag, target, draft state or assets. Its tag name stays reserved in its repository, at its path and wherever renames and transfers redirect that path. This holds against anyone with write or admin access to the repository or its owner, and anyone registering a freed owner name. Behavior follows github.com where tested, except that GitHub does not carry reservations along renames and transfers and retires the names of popular repositories instead.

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
- A claimed name cannot be created again as a tag or branch by the claiming repository or at a claimed path, because short refs like `@v1` fall back to a branch.
- Rename and transfer copy the claims of the repository and its old path to the new path, owner rename copies all claims under the old name.
- A repository cannot arrive at a path claiming one of its tag or branch names, a pull mirror not at a path with any claim.

## Accepted bypasses

- Site admins, direct database or disk access and `app.ini` are out of scope.
- Checks are not serialized with publication, so a write that passed its check can still change a release that locks meanwhile.
- A migration rejected for a claimed name stays in its migrating state, and the API still serves its git content.
- A branch that predates the claim of its name wins in legacy short-name URLs (`/raw/<name>`, `/src/<name>`) and the API `raw` endpoint's `ref`, and in other short refs once the tag is deleted.
- On case- or normalization-insensitive filesystems, refs like `refs/tags/V1` or `refs/TAGS/v1` share the loose ref file of `refs/tags/v1`, so pushing them can change or delete an immutable tag.
- No release attestations.
