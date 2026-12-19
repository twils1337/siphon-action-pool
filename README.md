# Siphon Action Pool (Sap)

Manually sync selected GitHub Actions workflow templates from a release of `twils1337/siphon-action-pool` into your repository while preserving local customizations.

## How to use

1. Copy [`config/siphon-config.yml`](./config/siphon-config.yml) to `siphon-config.yml` in your repository root and list the templates you want to sync (or set `actions: all` / `actions: none`). The action requires this config file in your repository root to work properly unless you pass `actions` directly.
2. Copy [`siphon-pool.yml`](./siphon-pool.yml) to `.github/workflows/siphon-pool.yml` on your default branch. If you used the old one-shot seed, replace it with this version. It is pinned to a pool release (`@vX.Y.Z`); see [Versions and updates](#versions-and-updates).
3. Copy [`config/dependabot.yml`](./config/dependabot.yml) to `.github/dependabot.yml` (or add its entry to the one you have), so Dependabot opens a PR for each new pool release.
4. Set `ACTION_POOL_TOKEN` to a credential that can write contents and workflow files and open pull requests. A classic PAT needs `repo` (or `public_repo` for public repositories) and `workflow`; a GitHub App token needs **Contents**, **Workflows**, and **Pull requests** write access. The default `GITHUB_TOKEN` cannot write workflow files.
5. Choose **Actions → Siphon Pool → Run workflow** on the default branch. The action is a Go program that is built on each run: GitHub-hosted runners already have Go, but a self-hosted runner needs Go 1.22 or later (for example, add `actions/setup-go` before the Siphon step). The workflow stays installed; there is no schedule. Each run syncs the templates of the release `siphon-pool.yml` is pinned to.

Siphon records the upstream version of each managed workflow and companion script under `.github/siphon/baselines/`. It pushes clean updates to the default branch, or opens a PR if branch rules require it. It retains local edits where it can combine them safely, including compatible changed input defaults. A merged workflow must still parse and have a consistent job graph (every `needs` names a job, with no cycles); otherwise it goes to review instead of being pushed. If you deselect a template or it disappears upstream, Siphon removes its tracked copies only if they are unmodified. When a template disappears upstream, Siphon records it under `.github/siphon/retired/`, so your config can keep naming it without failing later runs; you can remove it from the config at any time. It does not touch custom copies at different paths or edit your README.

**Reviewing changes:** A regular PR contains a JSON report for each group that needs review, including pre-existing customized files with no baseline. Each report under `.github/siphon/review/` contains the local and previous versions, a best-effort candidate, and `next_baseline` (the exact upstream state). Resolve the workflow and companion files in the PR, save `next_baseline` as the corresponding `.github/siphon/baselines/<name>.json` (or remove that baseline if it is `null`), and remove the review report before merging. If you merge a report without resolving it, Siphon will still report it as pending. Each run also closes any open `siphon/review-*` PR that no longer matches what Siphon would propose (for example, after the template changes again or you deselect it before merging), with a comment pointing to its replacement. Its branch is kept, so edits made on it are not lost.

## Versions and updates

The pool is released as `vX.Y.Z` tags with GitHub releases, and `siphon-pool.yml` pins one release. A pool change reaches your repository only when you move that pin, so you choose when to take each update:

1. When the pool publishes a release, Dependabot opens a PR in your repository that moves `twils1337/siphon-action-pool@vX.Y.Z` in `siphon-pool.yml` to it, with the release notes.
2. Merge that PR, then run **Siphon Pool** to sync the new release's templates.

The release only decides which pool you sync from. Whether a template has changed is still worked out from its content: Siphon compares each template with its recorded baseline, so a release that doesn't touch a template you use changes nothing.

The Dependabot config only updates the pool itself. If Dependabot also bumped actions inside synced workflows, those bumps would count as local edits and get in the way of later syncs; the pool's releases update them instead. To follow every release in a major version without PRs, you can pin `@v1` instead, but then updates arrive unannounced on the next run, as they did with `@main`.

**Releasing the pool:** run **Actions → Release → Run workflow** on `main` with the part of the version to bump (`patch`, `minor`, or `major`). It runs the tests, tags `main` as the next `vX.Y.Z` (the first release is `v1.0.0`), publishes a GitHub release with notes generated from the merged PRs, and moves the `vX` tag to it.

## Available actions

| Name | Description |
| --- | --- |
| `build-status-channel` | Separate build status badges for stable and beta releases. Copy it once per channel (`release-stable.yml` for `main`, `release-beta.yml` for `beta`): each copy runs `electron-release` for its branch and gets its own badge. `electron-release` must be switched to `workflow_call` (see the template's header). Siphon syncs only `build-status-channel.yml`; copies under other names are yours and aren't updated. |
| `claude` | Mention `@claude` in issues, PR comments, or reviews to run Claude Code in Actions. |
| `claude-pr` | Open a PR as `claude[bot]` via `repository_dispatch` (`claude-open-pr`). |
| `claude-replies` | Reply to PR review comments and resolve threads as `claude[bot]` via `repository_dispatch` (`claude-review-replies`). Also syncs `.github/scripts/review-replies.sh`. |
| `electron-package-check` | Build and smoke-test Windows NSIS and Linux AppImage/deb installers on packaging changes. |
| `electron-release` | Semantic-versioned GitHub release with Claude-summarized release notes and Windows/Linux installer builds. |
| `linux-config-test` | Run Python `ruff` + `unittest` and Ubuntu container e2e tests for `config-me`. |
| `rust-electron-ci` | Cross-platform Rust (`fmt`, `clippy`, `test`) + Node/pnpm/Electron CI with comment-gated PR runs (`"test"`). |
| `semver-label` | Auto-label PRs (`semver:major\|minor\|patch\|none`) via `scripts/release/label.mjs`. |
| `windows-powershell-test` | Run Windows PowerShell test suite (`.\tests\run-tests.ps1`), installing Tailscale via winget. |

Pass `all` to sync every template in the pool. `build-status-channel` needs setting up before it works (one copy per channel, and `electron-release` switched to `workflow_call`; see its header).

## Action inputs

| Input | Description |
| --- | --- |
| `config` | Path to the Siphon config file in the repository root. Defaults to `siphon-config.yml` (template: [`config/siphon-config.yml`](./config/siphon-config.yml)). |
| `actions` | Optional override: comma-, space-, or newline-separated action names (`.yml` suffix optional), `all`, or `none` to deselect all templates. When omitted, reads `actions` from `config`. |
| `token` | Credential for opening review PRs and closing superseded ones. Use the same workflow-capable token for checkout; without this input, the action can push clean changes but cannot open a PR. |
