#!/usr/bin/env bash
# Copies selected workflow templates from action-pool/templates into the
# calling repository's .github/workflows/, optionally removes the seed workflow
# itself, and commits + pushes the result as github-actions[bot].
set -euo pipefail

action_path="${ACTION_PATH:?ACTION_PATH is required}"
templates_dir="$action_path/templates"
actions_raw="${ACTIONS_LIST:?ACTIONS_LIST is required}"
overwrite="${OVERWRITE:-false}"
self_delete="${SELF_DELETE:-true}"

available_templates() {
  for f in "$templates_dir"/*.yml; do
    basename "$f" .yml
  done | sort
}

# Parse comma-, space-, or newline-separated action names.
mapfile -t requested < <(
  printf '%s\n' "$actions_raw" \
    | tr ', \t\r' '\n' \
    | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e 's/\.ya\?ml$//' \
    | awk 'NF && !seen[$0]++'
)

if [[ ${#requested[@]} -eq 0 ]]; then
  echo "::error::No actions specified in 'actions' input."
  exit 1
fi

if [[ ${#requested[@]} -eq 1 && "${requested[0]}" == "all" ]]; then
  mapfile -t requested < <(available_templates)
fi

# Validate all requested names before copying anything.
invalid=()
for name in "${requested[@]}"; do
  if [[ ! -f "$templates_dir/$name.yml" ]]; then
    invalid+=("$name")
  fi
done

if [[ ${#invalid[@]} -gt 0 ]]; then
  echo "::error::Unknown action(s): ${invalid[*]}"
  echo "Available actions:"
  available_templates | sed 's/^/  - /'
  exit 1
fi

mkdir -p .github/workflows
pulled_paths=()

for name in "${requested[@]}"; do
  dest=".github/workflows/$name.yml"
  if [[ -f "$dest" && "$overwrite" != "true" ]]; then
    echo "Skipping $dest (already exists; set overwrite: true to replace)"
    continue
  fi
  cp "$templates_dir/$name.yml" "$dest"
  pulled_paths+=("$dest")
  echo "Pulled $dest"

  # Companion scripts required by specific workflows.
  if [[ "$name" == "claude-replies" && -f "$templates_dir/scripts/review-replies.sh" ]]; then
    mkdir -p .github/scripts
    cp "$templates_dir/scripts/review-replies.sh" ".github/scripts/review-replies.sh"
    chmod +x ".github/scripts/review-replies.sh"
    echo "Pulled .github/scripts/review-replies.sh"
  fi
done

# Auto-detect and delete the seed workflow from GITHUB_WORKFLOW_REF.
if [[ "$self_delete" == "true" && -n "${GITHUB_WORKFLOW_REF:-}" && -n "${GITHUB_REPOSITORY:-}" ]]; then
  # GITHUB_WORKFLOW_REF format: owner/repo/.github/workflows/siphon-pool.yml@refs/heads/main
  trimmed="${GITHUB_WORKFLOW_REF#"${GITHUB_REPOSITORY}/"}"
  seed_workflow="${trimmed%@*}"

  if [[ "$seed_workflow" == .github/workflows/* && -f "$seed_workflow" ]]; then
    is_pulled=false
    for p in "${pulled_paths[@]}"; do
      if [[ "$p" == "$seed_workflow" ]]; then
        is_pulled=true
        break
      fi
    done
    if [[ "$is_pulled" == "false" ]]; then
      rm -f "$seed_workflow"
      echo "Deleted seed workflow: $seed_workflow"
    else
      echo "Skipping self-delete: $seed_workflow was one of the pulled workflows."
    fi
  fi
fi

git add -A .github
if git diff --cached --quiet; then
  echo "No workflow changes to commit."
  exit 0
fi

git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"

git commit -m "Siphoning actions from pool..."

if ! git push; then
  echo "::error::Failed to push workflow changes. GitHub blocks the default GITHUB_TOKEN from modifying .github/workflows/*. Pass a PAT or GitHub App token with the 'workflow' scope to actions/checkout (e.g. token: \${{ secrets.ACTION_POOL_TOKEN }})."
  exit 1
fi
