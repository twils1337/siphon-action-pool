# Siphon Action Pool (Sap)

Sync selected GitHub Actions workflow templates from a release of `twils1337/siphon-action-pool` into your repository while preserving local customizations.

## How to use

1. Copy [`config/siphon-config.yml`](./config/siphon-config.yml) to `siphon-config.yml` in your repository root and list the templates you want to sync (or set `actions: all` / `actions: none`). The action requires this config file in your repository root to work properly unless you pass `actions` directly.
2. Copy [`siphon-pool.yml`](./siphon-pool.yml) to `.github/workflows/siphon-pool.yml` on your default branch. If you used the old one-shot seed, replace it with this version. It is pinned to a pool release (`@vX.Y.Z`); see [Versions and updates](#versions-and-updates).
3. Copy [`config/dependabot.yml`](./config/dependabot.yml) to `.github/dependabot.yml` (or add its entry to the one you have), so Dependabot opens a PR for each new pool release.
4. Set `ACTION_POOL_TOKEN` to a credential that can write contents and workflow files and open pull requests. A classic PAT needs `repo` (or `public_repo` for public repositories) and `workflow`; a GitHub App token needs **Contents**, **Workflows**, and **Pull requests** write access. The default `GITHUB_TOKEN` cannot write workflow files.
5. Merge these files into the default branch, which starts the first sync. After that, **Siphon Pool** runs when a change to `siphon-config.yml` or `siphon-pool.yml` (such as a new pinned version) is merged there, or by hand with **Actions → Siphon Pool → Run workflow**. Siphon changes neither file, so its own pushes don't start it again. If your default branch is not `main` or `master`, add its name to `branches` in `siphon-pool.yml`. The action is a Go program that is built on each run: GitHub-hosted runners already have Go, but a self-hosted runner needs Go 1.22 or later (for example, add `actions/setup-go` before the Siphon step). The workflow stays installed; there is no schedule. Each run syncs the templates of the release `siphon-pool.yml` is pinned to.

Siphon records the upstream version of each managed workflow and companion script under `.github/siphon/baselines/`. It pushes clean updates to the default branch, or opens a PR if branch rules require it. A pushed sync only changes files: its commit says `[skip ci]`, so it doesn't start your workflows. A PR still runs the checks it normally would. It retains local edits where it can combine them safely, including compatible changed input defaults. A merged workflow must still parse and have a consistent job graph (every `needs` names a job, with no cycles); otherwise it goes to review instead of being pushed. If you deselect a template or it disappears upstream, Siphon removes its tracked copies only if they are unmodified. When a template disappears upstream, Siphon records it under `.github/siphon/retired/`, so your config can keep naming it without failing later runs; you can remove it from the config at any time. It does not touch custom copies at different paths or edit your README.

**Reviewing changes:** A regular PR contains a JSON report for each group that needs review, including pre-existing customized files with no baseline. Each report under `.github/siphon/review/` contains the local and previous versions, a best-effort candidate, and `next_baseline` (the exact upstream state). Resolve the workflow and companion files in the PR, save `next_baseline` as the corresponding `.github/siphon/baselines/<name>.json` (or remove that baseline if it is `null`), and remove the review report before merging. If you merge a report without resolving it, Siphon will still report it as pending. Each run also closes any open `siphon/review-*` PR that no longer matches what Siphon would propose (for example, after the template changes again or you deselect it before merging), with a comment pointing to its replacement. Its branch is kept, so edits made on it are not lost.

## Versions and updates

The pool is released as `vX.Y.Z` tags with GitHub releases, and `siphon-pool.yml` pins one release. A pool change reaches your repository only when you move that pin, so you choose when to take each update:

1. When the pool publishes a release, Dependabot opens a PR in your repository that moves `twils1337/siphon-action-pool@vX.Y.Z` in `siphon-pool.yml` to it, with the release notes.
2. Merge that PR. That starts **Siphon Pool**, which syncs the new release's templates.

The release only decides which pool you sync from. Whether a template has changed is still worked out from its content: Siphon compares each template with its recorded baseline, so a release that doesn't touch a template you use changes nothing.

The Dependabot config only updates the pool itself. If Dependabot also bumped actions inside synced workflows, those bumps would count as local edits and get in the way of later syncs; the pool's releases update them instead. To follow every release in a major version without PRs, you can pin `@v1` instead, but then updates arrive unannounced on the next run, as they did with `@main`.

**Releasing the pool:** merging a pull request into `main` releases it ([`action-semver`](./.github/workflows/action-semver.yml), which only this repository uses). The bump follows the PR's `semver:` label, and the version gets a `v` in front. `docs/`, `ci/` and `test/` branches release nothing, so swap the label if one of them changes a template.

To release by hand, run **Actions → Release → Run workflow** on `main` with the part of the version to bump (`patch`, `minor`, or `major`). It runs the tests, tags `main` as the next `vX.Y.Z` (the first release is `v1.0.0`), publishes a GitHub release with notes generated from the merged PRs, and moves the `vX` tag to it.

## Available actions

| Name | Description |
| --- | --- |
| `android-ci` | Android (Gradle) unit tests, lint and release build after merges to `main`, with comment-gated PR runs (`"test"`). Skips docs-only changes and needs no signing key. |
| `android-release` | Semantic-versioned GitHub release with signed APKs of every app module when a PR is merged into `main`, or by hand with a chosen bump. Needs [setting up](#setting-up-android-release). Also syncs `.github/scripts/android-sign.sh` and `.github/scripts/semver.mjs`. |
| `build-status-channel` | Separate build status badges for stable and beta releases. Copy it once per channel (`release-stable.yml` for `main`, `release-beta.yml` for `beta`): each copy runs `electron-release` for its branch and gets its own badge. `electron-release` must be switched to `workflow_call` (see the template's header). Siphon syncs only `build-status-channel.yml`; copies under other names are yours and aren't updated. |
| `claude` | Mention `@claude` in issues, PR comments, or reviews to run Claude Code in Actions. |
| `claude-pr` | Open a PR as `claude[bot]` via `repository_dispatch` (`claude-open-pr`). |
| `claude-replies` | Reply to PR review comments and resolve threads as `claude[bot]` via `repository_dispatch` (`claude-review-replies`). Also syncs `.github/scripts/review-replies.sh`. |
| `electron-package-check` | Build and smoke-test Windows NSIS and Linux AppImage/deb installers on packaging changes, with the app in `app/` and its electron-builder config in `app/build/`. Caches the Electron, installer tool and bundled Git downloads; PR runs only read those caches. |
| `electron-release` | Semantic-versioned GitHub release with Claude-summarized release notes and Windows/Linux installer builds. Uses the same folders and shares its download caches with `electron-package-check`. |
| `linux-config-test` | Run Python `ruff` + `unittest` and Ubuntu container e2e tests for `config-me`. |
| `rust-electron-ci` | Cross-platform Rust (`fmt`, `clippy`, `test`) + Node/pnpm/Electron CI with comment-gated PR runs (`"test"`). Other comments don't interrupt a running test. |
| `semver-label` | Auto-label PRs (`semver:major\|minor\|patch\|none`) from the branch prefix, title and description, one run per PR at a time. Works on its own and also syncs `.github/scripts/semver.mjs`, which `android-release` shares; a repository with its own `scripts/release/label.mjs` keeps using that. |
| `windows-powershell-test` | Run Windows PowerShell test suite (`.\tests\run-tests.ps1`), installing Tailscale via winget. |

Pass `all` to sync every template in the pool. Two of them need setting up before they work: `build-status-channel` (one copy per channel, and `electron-release` switched to `workflow_call`; see its header) and `android-release` (below).

### Setting up `android-release`

1. Add the signing key as repository secrets: `KEYSTORE_BASE64` (the keystore file in base64), `KEYSTORE_PASSWORD`, `KEY_ALIAS`, and `KEY_PASSWORD` if it differs from the keystore's. Without them a release stops before it builds and publishes nothing.
2. Make each app module take its version from the `versionName` and `versionCode` Gradle properties, which the release passes in.

Gradle needs no signing setup: the workflow signs the APKs after the build. The template's header has the Gradle lines, the version rules and the other settings.

## Action inputs

| Input | Description |
| --- | --- |
| `config` | Path to the Siphon config file in the repository root. Defaults to `siphon-config.yml` (template: [`config/siphon-config.yml`](./config/siphon-config.yml)). |
| `actions` | Optional override: comma-, space-, or newline-separated action names (`.yml` suffix optional), `all`, or `none` to deselect all templates. When omitted, reads `actions` from `config`. |
| `token` | Credential for opening review PRs and closing superseded ones. Use the same workflow-capable token for checkout; without this input, the action can push clean changes but cannot open a PR. |
