# Versioning of the mechanize-dk fork

## The rule

Fork releases are tagged

```
v<upstream major>.<upstream minor>.<100 + n>
```

- `<upstream major>.<upstream minor>` is the upstream release the fork is currently based on.
- `n` starts at 0 for the first fork release on that upstream base and increases by 1 for each following fork release on the same base.
- After syncing to a new upstream minor or major, `n` starts again at 0.

| Fork is based on upstream | Fork releases                        |
|---------------------------|--------------------------------------|
| 5.8.x                     | `v5.8.100`, `v5.8.101`, `v5.8.102` … |
| 5.9.x                     | `v5.9.100`, `v5.9.101` …             |
| 6.0.x                     | `v6.0.100`, `v6.0.101` …             |

The fork is currently based on upstream `v5.8.0`. **The first release under this scheme is `v5.8.100`.**

Every fork release is a patch-level bump in this scheme, whether it is a bug fix or a new feature. The major and minor numbers only say which upstream release the fork contains.

## Why

Upstream ([e-breuninger/terraform-provider-netbox](https://github.com/e-breuninger/terraform-provider-netbox)) ships its own patch releases, and its tags end up in local clones when upstream is fetched. If the fork numbers its releases in the same low patch range, the same tag name ends up meaning two different commits. Upstream patch numbers stay low, so starting the fork's at 100 keeps the two apart.

This has already happened twice:

| Tag      | Fork commit | Upstream commit |
|----------|-------------|-----------------|
| `v5.2.1` | `1fea5bb`   | `96dd30f`       |
| `v5.8.0` | `ca61d84`   | `f9ad21d`       |

## Releases made before this scheme

`v5.2.1` to `v5.2.5`, `v5.8.0` and `v5.8.1` were released before the scheme was adopted. They stay as they are: do not move, delete or re-create them. Published provider versions are immutable for anyone who has them in a lock file.

`v5.8.100` sorts after `v5.8.1`, so version constraints such as `~> 5.8` pick up the new releases without changes.

## How to release

1. Get the current tags from the fork: `git fetch --tags origin`.
2. Find the upstream release the fork is based on (the latest "Synced with upstream" entry in [CHANGELOG.md](CHANGELOG.md)).
3. Pick the next number: the highest existing `v<major>.<minor>.1xx` tag on `origin` plus one, or `.100` if there is none for that upstream base.
4. Give the CHANGELOG section that version number and a release date.
5. Tag an explicit commit hash and push that one tag:

   ```bash
   git tag v5.8.100 <commit-hash>
   git push origin v5.8.100
   ```

Never run `git push --tags`. A clone that has fetched upstream holds upstream's tags too, and that command would publish them to the fork and trigger releases for them.

Pushing the tag starts the GoReleaser workflow, which builds and signs the release. The version is taken from the tag; there is no version constant in the source to edit.
