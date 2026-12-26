# Downstream Fork Policy — `DataEraserC/nur-packages`

This directory isolates the DataEraserC fork's policy from upstream
[`xddxdd/nur-packages`](https://github.com/xddxdd/nur-packages), so merges from
upstream stay conflict-free.

## Goals

- Track upstream for most packages, but maintain a small, **downstream-owned** set.
- **Never edit upstream-owned files.** Disable an unwanted upstream workflow via
  repository settings (`gh workflow disable <id>`), never by editing/deleting it.
- Keep all downstream behaviour in downstream-only files, documented here.

Downstream package workarounds (packages that exist only to work around an
upstream bug or client behavior) are registered in
[WORKAROUNDS.md](WORKAROUNDS.md).

## Features — what this fork maintains

| ID | Item | Status | Notes / removal |
| --- | --- | --- | --- |
| `DS-NUR-01` | Downstream CI: `dataeraserc-build-cache.yml`, `dataeraserc-auto-update.yml`, `mirror_to_gitee.yml` | active | Build/cache + update only own packages; mirror to Gitee. |
| `DS-NUR-02` | Own packages under `pkgs/uncategorized-DataEraserC/**` (selected by `helpers/own-packages.nix`) | active | The only packages this fork builds, caches, and updates. |
| `DS-NUR-03` | `codeg-server-nightly` | temporary (implemented this way for now) | Backend built from `spacering-net/codeg` main HEAD, `web/` reused from the latest release; frontend/backend versions may differ. Switch back to the released package once it includes the ACP `clientInfo` fix (PR #1496). |
| `DS-NUR-04` | README/howto templates `downstream/readme.nix`, `downstream/howto.nix`, overriding `_meta` from `pkgs/uncategorized-DataEraserC/default.nix` | active | Keeps upstream `pkgs/_meta/*` untouched; `nix build .#_meta.readme` still resolves to the downstream template. |

## GitHub Actions — enabled (downstream-owned)

| Workflow | Purpose | Trigger |
| --- | --- | --- |
| `dataeraserc-build-cache.yml` | Build own packages and push them to the `dataeraserc` cachix; optional `packages` input builds only a chosen subset | push `main`/`master`, schedule `35 4 * * *`, manual |
| `dataeraserc-auto-update.yml` | Nightly **own-package** update (`tools/update-package --own`) plus auto-commit | schedule `13 20 * * *`, manual |
| `mirror_to_gitee.yml` | Mirror this repository to Gitee | push `main`, manual |

## GitHub Actions — disabled (upstream-owned, via repository settings)

| Workflow | Why disabled |
| --- | --- |
| `build.yml` | Upstream CI; its `update-nur` step calls `?repo=xddxdd`, and its eval/build duplicates what the downstream workflows already do |
| `auto-update.yml` | Upstream nightly that updates **all** packages (including inherited upstream ones) — churn and duplicate of `dataeraserc-auto-update.yml` |

Expected state (verify with `gh workflow list -R DataEraserC/nur-packages --all`):
`build.yml` and `auto-update.yml` are `disabled_manually`; the three
`dataeraserc-*`/`mirror_to_gitee` workflows are `active`.

## NUR

This fork is **not** registered in NUR. The NUR [`repos.json`](https://github.com/nix-community/NUR/blob/master/repos.json)
only supports whole-repository entries (no package subset), and registering a
full upstream fork would re-register every inherited `xddxdd` package. There is
therefore **no `update-nur` step** downstream.

## Configuration (repository secrets)

- `CACHIX_AUTH_TOKEN`, `CACHIX_SIGNING_KEY` — push to the `dataeraserc` cachix
- `AUTOMERGE_TOKEN` — auth for the nightly auto-update commit/push
- `SSH_PRIVATE_KEY_GITEE_MIRROR` — Gitee mirror
- default `GITHUB_TOKEN` — access tokens for flake inputs

## Downstream-only packages

Own packages live under `pkgs/uncategorized-DataEraserC/`; they are the only
packages this fork builds, caches, and updates. See `helpers/own-packages.nix`.
`codeg-server-nightly` is currently the one downstream-only package that needs a
removal note (see `DS-NUR-03` above).
