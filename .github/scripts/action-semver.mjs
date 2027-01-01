// Works out this repository's next version when a pull request is merged, for
// .github/workflows/action-semver.yml. Uses the same rules as semver-label
// (semver.mjs), but the tags have a `v` in front. Writes step outputs:
// tag (empty when nothing is released) and previous.
import { execFileSync } from 'node:child_process'
import { appendFileSync, readFileSync } from 'node:fs'
import { decideBump, nextVersion, releaseTags } from './semver.mjs'

/** The versions of the `vX.Y.Z` tags that git lists, oldest first, without the `v`. */
function versions(...filter) {
  const tags = execFileSync('git', ['tag', ...filter], { encoding: 'utf8' }).split('\n')
  return releaseTags(tags.filter((tag) => tag.startsWith('v')).map((tag) => tag.slice(1)))
}

const { pull_request: pr } = JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, 'utf8'))
const { bump, reason } = decideBump({
  branch: pr.head.ref,
  title: pr.title,
  body: pr.body ?? '',
  labels: pr.labels.map((label) => label.name)
})

const all = versions('--list')
// Running again on a released commit finishes that release. An old commit that
// a newer release already has is not released again.
const existing = versions('--points-at', 'HEAD').at(-1)
const newer = versions('--contains', 'HEAD').at(-1)
const next = existing ?? (newer ? null : nextVersion({ bump, tags: all, initial: '1.0.0' }))
const previous = all.filter((version) => version !== next).at(-1)

if (next) console.log(`Releasing v${next} (${bump}: ${reason}).`)
else console.log(newer ? `Nothing to release: v${newer} already has this commit.` : `Nothing to release (${reason}).`)
appendFileSync(
  process.env.GITHUB_OUTPUT,
  `tag=${next ? `v${next}` : ''}\nprevious=${previous ? `v${previous}` : ''}\n`
)
