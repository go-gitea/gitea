# Immutable releases

A published immutable release never changes its tag, target, draft state or assets. Its tag name stays reserved in its repository, at its path, and wherever that path redirects after renames and transfers. This holds against anyone with write or admin access to the repository or its owner. Behavior follows github.com where tested, except that GitHub does not carry reservations along renames and transfers.

## Data

- `release.is_immutable` is only set by `LockRelease`. On an `is_tag` row it marks the tag of a deleted immutable release.
- `immutable_tag` permanently claims an exact tag name for a `repo_id` and a lowercased path.
- The Releases unit config `ImmutableReleases` enables it, `immutable_releases` in the API. Pull mirrors cannot enable it. Removing the Releases unit resets the setting.

## Locking

- A release locks when it is published, whether new, from a draft or from a tag, and on any edit of an already published release.
- A tag push does not publish a draft while enabled.
- Disabling keeps existing locks and claims.
- Title, notes, prerelease and latest stay editable.

## Tags

- The tag of an existing immutable release cannot be moved or deleted.
- Once the release is deleted, its tag can be deleted but never becomes a release again.
- A claimed name cannot be created again by the claiming repository or at a claimed path.
- Rename and transfer copy the claims of the repository and its old path to the new path, owner rename copies all claims under the old owner name. Old paths redirect to the new ones.
- A repository cannot arrive at a path that claims one of its tag names, and a pull mirror cannot arrive at a path with any claim.

## Accepted bypasses

- Site admins, direct database or disk access and `app.ini` are out of scope.
- Checks are not serialized with publication, so a push, edit or asset change that passed its check can still change a release that locks meanwhile.
- A migration rejected for a claimed name stays in its migrating state, and the API still serves its git content.
- A branch named like a claimed tag wins in legacy short-name URLs (`/raw/<name>`, `/src/<name>`) and the API `raw` endpoint's `ref`. Tag URLs, archives and release downloads resolve the tag.
- On case-insensitive filesystems, tag names that differ only in case, or in Unicode normalization on macOS, share one ref file, so pushing such a variant can change or delete an immutable tag.
- No release attestations.
