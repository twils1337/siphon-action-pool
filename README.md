# action-pool

Central pool of reusable GitHub Actions workflows (`workflow_call`). Any repository (public or private) can opt into **only** the workflows it needs by adding a small caller workflow in its own `.github/workflows/` directory.

## Available workflows

| Workflow | Description | Secrets | Source |
| --- | --- | --- | --- |
| [`claude.yml`](./.github/workflows/claude.yml) | Mention `@claude` in issues, PR comments, or reviews to run Claude Code in Actions. | `CLAUDE_CODE_OAUTH_TOKEN` | `megalodon` (newest) |
| [`claude-pr.yml`](./.github/workflows/claude-pr.yml) | Open a PR as `claude[bot]` via `repository_dispatch` (`claude-open-pr`). | `CLAUDE_CODE_OAUTH_TOKEN` | `megalodon` / `doc-tRust` |
| [`claude-replies.yml`](./.github/workflows/claude-replies.yml) | Reply to PR review comments and resolve threads as `claude[bot]` via `repository_dispatch` (`claude-review-replies`). Uses [`scripts/review-replies.sh`](./scripts/review-replies.sh) directly from this repo. | `CLAUDE_CODE_OAUTH_TOKEN` | `megalodon` |
| [`semver-label.yml`](./.github/workflows/semver-label.yml) | Auto-label PRs (`semver:major\|minor\|patch\|none`) via `scripts/release/label.mjs`. | — | `megalodon` |
| [`rust-electron-ci.yml`](./.github/workflows/rust-electron-ci.yml) | Cross-platform Rust (`fmt`, `clippy`, `test`) + Node/pnpm/Electron CI with comment-gated PR runs (`"test"`). | — | `megalodon` |
| [`electron-package-check.yml`](./.github/workflows/electron-package-check.yml) | Build and smoke-test Windows NSIS and Linux AppImage/deb installers on packaging changes. | — | `megalodon` |
| [`electron-release.yml`](./.github/workflows/electron-release.yml) | Semantic-versioned GitHub release with Claude-summarized release notes and Windows/Linux installer builds. | `CLAUDE_CODE_OAUTH_TOKEN` (optional) | `megalodon` |
| [`windows-powershell-test.yml`](./.github/workflows/windows-powershell-test.yml) | Run Windows PowerShell test suite (`.\tests\run-tests.ps1`), optionally installing Tailscale first. | — | `windows-config` |
| [`linux-config-test.yml`](./.github/workflows/linux-config-test.yml) | Run Python `ruff` + `unittest` and Ubuntu container e2e tests for `config-me`. | — | `linux-config` |

## Usage

Add a **single** `.github/workflows/action-pool.yml` file to the target repository that enables only the triggers and jobs that repository needs. You can pin `@main` or a specific commit SHA / tag.

### Example: Single `.github/workflows/action-pool.yml` pulling only `claude` + `claude-pr`

```yaml
name: Action Pool

on:
  issue_comment:
    types: [created]
  pull_request_review_comment:
    types: [created]
  pull_request_review:
    types: [submitted]
  issues:
    types: [opened, assigned]
  repository_dispatch:
    types: [claude-open-pr]

jobs:
  claude:
    if: >-
      (github.event_name == 'issue_comment' && contains(github.event.comment.body, '@claude')) ||
      (github.event_name == 'pull_request_review_comment' && contains(github.event.comment.body, '@claude')) ||
      (github.event_name == 'pull_request_review' && contains(github.event.review.body, '@claude')) ||
      (github.event_name == 'issues' && (contains(github.event.issue.body, '@claude') || contains(github.event.issue.title, '@claude')))
    uses: twils1337/action-pool/.github/workflows/claude.yml@main
    permissions:
      contents: write
      pull-requests: write
      issues: write
      id-token: write
      actions: read
    secrets: inherit

  claude-pr:
    if: github.event_name == 'repository_dispatch' && github.event.action == 'claude-open-pr'
    uses: twils1337/action-pool/.github/workflows/claude-pr.yml@main
    permissions:
      contents: read
      pull-requests: write
      id-token: write
    secrets: inherit
```

Add or remove jobs (and their matching `on:` triggers) in that single file to control exactly which workflows from `twils1337/action-pool` a repository uses.
