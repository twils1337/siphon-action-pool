# Siphon Action Pool (Sap)

A way to seed a repo with actions from `twils1337/siphon-action-pool@main` that pulls **only** the workflows/actions you request into a repository, commits them as `github-actions[bot]`, and deletes the seed workflow automatically.

## How to use

1. Copy [`siphon-pool.yml`](./siphon-pool.yml) into your repository at `.github/workflows/siphon-pool.yml`:

```yaml
name: Siphon Pool

on:
  workflow_dispatch:
    inputs:
      actions:
        description: Comma- or space-separated actions to pull from twils1337/siphon-action-pool (or "all")
        type: string
        required: true
        default: "claude, claude-pr, claude-replies"

permissions:
  contents: write

jobs:
  siphon:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v6
        with:
          # Required: GitHub blocks the default GITHUB_TOKEN from creating or
          # deleting files under .github/workflows/. Use a PAT or GitHub App
          # token with the `workflow` (and `contents: write`) scope.
          token: ${{ secrets.ACTION_POOL_TOKEN }}

      - uses: twils1337/siphon-action-pool@main
        with:
          actions: ${{ inputs.actions }}
```

2. Run **Actions → Siphon Pool → Run workflow** and pass the list of actions you want (for example: `claude, claude-pr, windows-powershell-test`).
3. The action downloads each requested workflow into `.github/workflows/` (plus any companion scripts such as `.github/scripts/review-replies.sh` for `claude-replies`), deletes `.github/workflows/siphon-pool.yml`, and commits + pushes the result as `github-actions[bot]`.
4. Run `git pull` locally and customize the workflows as needed.

## Available actions

| Name | Description |
| --- | --- |
| `claude` | Mention `@claude` in issues, PR comments, or reviews to run Claude Code in Actions. |
| `claude-pr` | Open a PR as `claude[bot]` via `repository_dispatch` (`claude-open-pr`). |
| `claude-replies` | Reply to PR review comments and resolve threads as `claude[bot]` via `repository_dispatch` (`claude-review-replies`). Also pulls `.github/scripts/review-replies.sh`. |
| `semver-label` | Auto-label PRs (`semver:major\|minor\|patch\|none`) via `scripts/release/label.mjs`. |
| `rust-electron-ci` | Cross-platform Rust (`fmt`, `clippy`, `test`) + Node/pnpm/Electron CI with comment-gated PR runs (`"test"`). |
| `electron-package-check` | Build and smoke-test Windows NSIS and Linux AppImage/deb installers on packaging changes. |
| `electron-release` | Semantic-versioned GitHub release with Claude-summarized release notes and Windows/Linux installer builds. |
| `build-status-channel` | Separate build status badges for stable and beta releases. Copy it once per channel (`release-stable.yml` for `main`, `release-beta.yml` for `beta`): each copy runs `electron-release` for its branch and gets its own badge. `electron-release` must be switched to `workflow_call` (see the template's header). |
| `windows-powershell-test` | Run Windows PowerShell test suite (`.\tests\run-tests.ps1`), installing Tailscale via winget. |
| `linux-config-test` | Run Python `ruff` + `unittest` and Ubuntu container e2e tests for `config-me`. |

Pass `all` to pull every template in the pool. `build-status-channel` needs setting up before it works (one copy per channel, and `electron-release` switched to `workflow_call`; see its header).

## Action inputs

| Input | Description |
| --- | --- |
| `actions` | *(required)* Comma-, space-, or newline-separated action names (`.yml` suffix optional), or `all`. Existing workflows with matching names are overwritten, and the seed workflow deletes itself after committing. |
