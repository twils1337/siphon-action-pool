#!/usr/bin/env bash
# Posts replies to pull request review comments and resolves their threads.
# Used by .github/workflows/claude-replies.yml, which runs it with the Claude
# GitHub App's token (GH_TOKEN) so the replies come from claude[bot].
#
# Usage: review-replies.sh <payload.json>
#   {"pr": 11, "replies": [{"comment_id": 123, "body": "…markdown…", "resolve": true}]}
# "resolve" defaults to true.
set -euo pipefail

payload=$1
repo=${GITHUB_REPOSITORY:?}
pr=$(jq -r '.pr' "$payload")
[[ $pr =~ ^[0-9]+$ ]] || { echo "pr must be a number"; exit 1; }
count=$(jq '.replies | length' "$payload")
[[ $count -gt 0 ]] || { echo "no replies"; exit 1; }

# Review threads of the pull request: thread id and its first comment's id.
threads=$(gh api graphql -F owner="${repo%/*}" -F name="${repo#*/}" -F pr="$pr" -f query='
  query($owner: String!, $name: String!, $pr: Int!) {
    repository(owner: $owner, name: $name) {
      pullRequest(number: $pr) {
        reviewThreads(first: 100) {
          nodes { id isResolved comments(first: 1) { nodes { databaseId } } }
        }
      }
    }
  }' --jq '.data.repository.pullRequest.reviewThreads.nodes')

failed=0
for i in $(seq 0 $((count - 1))); do
  id=$(jq -r ".replies[$i].comment_id" "$payload")
  [[ $id =~ ^[0-9]+$ ]] || { echo "reply $i: comment_id must be a number"; failed=1; continue; }
  jq -r ".replies[$i].body" "$payload" > "$RUNNER_TEMP/reply.md"
  if gh api -X POST "repos/$repo/pulls/$pr/comments/$id/replies" -F body=@"$RUNNER_TEMP/reply.md" --silent; then
    echo "replied to $id"
  else
    echo "could not reply to $id"; failed=1; continue
  fi
  if [[ $(jq -r ".replies[$i].resolve // true" "$payload") == true ]]; then
    thread=$(jq -r --argjson id "$id" '.[] | select(.comments.nodes[0].databaseId == $id and (.isResolved | not)) | .id' <<<"$threads")
    if [[ -n $thread ]]; then
      gh api graphql -f id="$thread" -f query='mutation($id: ID!) { resolveReviewThread(input: {threadId: $id}) { thread { id } } }' --silent
      echo "resolved the thread of $id"
    fi
  fi
done
exit $failed
