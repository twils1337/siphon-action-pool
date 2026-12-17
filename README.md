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

Add a thin caller file in the target repo's `.github/workflows/` directory for **only** the workflows that repo needs. You can pin `@main` or a specific commit SHA / tag.

### Example: Claude bot (`claude.yml`)

```yaml
name: Claude

on:
  issue_comment:
    types: [created]
  pull_request_review_comment:
    types: [created]
  pull_request_review:
    types: [submitted]
  issues:
    types: [opened, assigned]

jobs:
  claude:
    uses: twils1337/action-pool/.github/workflows/claude.yml@main
    permissions:
      contents: write
      pull-requests: write
      issues: write
      id-token: write
      actions: read
    secrets: inherit
```

### Example: Claude opens a PR (`claude-pr.yml`)

```yaml
name: Claude opens a pull request

on:
  repository_dispatch:
    types: [claude-open-pr]

jobs:
  open-pr:
    uses: twils1337/action-pool/.github/workflows/claude-pr.yml@main
    permissions:
      contents: read
      pull-requests: write
      id-token: write
    secrets: inherit
```

### Example: Claude replies to review comments (`claude-replies.yml`)

```yaml
name: Claude replies to review comments

on:
  repository_dispatch:
    types: [claude-review-replies]

jobs:
  reply:
    uses: twils1337/action-pool/.github/workflows/claude-replies.yml@main
    permissions:
      contents: read
      pull-requests: write
      id-token: write
    secrets: inherit
```

### Example: Semver label (`semver-label.yml`)

```yaml
name: Semver label

on:
  pull_request:
    types: [opened, reopened, edited]
    branches: [main, beta]

jobs:
  label:
    uses: twils1337/action-pool/.github/workflows/semver-label.yml@main
    permissions:
      contents: read
      issues: write
      pull-requests: write
```

### Example: Windows PowerShell test (`windows-powershell-test.yml`)

```yaml
name: test

on:
  pull_request:
    branches: [main]
  workflow_dispatch:

jobs:
  windows:
    uses: twils1337/action-pool/.github/workflows/windows-powershell-test.yml@main
```

### Example: Linux config test (`linux-config-test.yml`)

```yaml
name: test

on:
  push:
  pull_request:
  workflow_dispatch:

jobs:
  test:
    uses: twils1337/action-pool/.github/workflows/linux-config-test.yml@main
```
