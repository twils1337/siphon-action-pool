#!/usr/bin/env node
// Works out versions from pull requests, for the semver-label and
// android-release workflows, so a pull request's label always shows what
// merging it will release. Synced from siphon-action-pool to
// .github/scripts/semver.mjs. Needs nothing but Node and git.
//
//   semver.mjs label     puts a `semver:` label on the pull request of this event
//   semver.mjs version   works out the version to release, as step outputs
//
// To change which branches release what, edit BRANCH_BUMPS. Siphon keeps the edit.
import { execFileSync } from 'node:child_process'
import { appendFileSync, readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

/** What merging a branch bumps, by the start of its name (the longest match wins). */
export const BRANCH_BUMPS = {
  major: 'major',
  breaking: 'major',
  feat: 'minor',
  feature: 'minor',
  fix: 'patch',
  hotfix: 'patch',
  perf: 'patch',
  refactor: 'patch',
  style: 'patch',
  chore: 'patch',
  build: 'patch',
  deps: 'patch',
  revert: 'patch',
  // These change nothing that ships in the app, so they don't release.
  docs: 'none',
  ci: 'none',
  test: 'none',
  tests: 'none',
  siphon: 'none', // Siphon's own review pull requests.
  'dependabot/github_actions': 'none' // Includes moving the Siphon pin.
}

/** Used when a branch has no prefix or one not listed above. */
export const DEFAULT_BUMP = 'patch'

const SEMVER_LABEL = /^semver:\s*(major|minor|patch|none)$/i

/**
 * How a merged pull request bumps the version, in this order:
 * 1. A `semver:major|minor|patch|none` label wins.
 * 2. A breaking change is major: `feat!/x` as the branch, `feat!: …` or
 *    `fix(core)!: …` as the title, or a `BREAKING CHANGE:` line in the description.
 * 3. Otherwise the branch prefix decides (BRANCH_BUMPS, else DEFAULT_BUMP).
 */
export function decideBump({ branch, title = '', body = '', labels = [] }) {
  for (const label of labels) {
    const match = SEMVER_LABEL.exec(label.trim())
    if (match) return { bump: match[1].toLowerCase(), reason: `label ${label.trim()}` }
  }
  const parts = branch.toLowerCase().split('/').slice(0, -1)
  if (parts[0]?.endsWith('!')) return { bump: 'major', reason: `breaking-change "!" in the branch prefix ${parts[0]}/` }
  if (/^[a-z]+(\([^)]*\))?!:/i.test(title.trim())) return { bump: 'major', reason: 'breaking-change "!" in the title' }
  if (/^BREAKING[ -]CHANGE:/m.test(body)) return { bump: 'major', reason: 'BREAKING CHANGE: in the description' }
  for (let n = parts.length; n > 0; n--) {
    const prefix = parts.slice(0, n).join('/')
    if (Object.hasOwn(BRANCH_BUMPS, prefix)) return { bump: BRANCH_BUMPS[prefix], reason: `branch prefix ${prefix}/` }
  }
  return { bump: DEFAULT_BUMP, reason: parts.length ? `unknown branch prefix ${parts[0]}/` : 'branch has no prefix' }
}

/** `1.2.3` as numbers, or null. Tags have no `v`; pre-releases are not counted. */
export function parseVersion(text) {
  const match = /^(\d+)\.(\d+)\.(\d+)$/.exec(text)
  return match && match.slice(1).map(Number)
}

/** The `X.Y.Z` tags in a list, oldest version first. */
export function releaseTags(tags) {
  return tags
    .filter(parseVersion)
    .map((tag) => [tag, parseVersion(tag)])
    .sort(([, a], [, b]) => a[0] - b[0] || a[1] - b[1] || a[2] - b[2])
    .map(([tag]) => tag)
}

/** The version after the latest tag, `initial` when there is none, or null for bump `none`. */
export function nextVersion({ bump, tags, initial }) {
  if (bump === 'none') return null
  const latest = releaseTags(tags).at(-1)
  if (!latest) return initial
  const [major, minor, patch] = parseVersion(latest)
  if (bump === 'major') return `${major + 1}.0.0`
  if (bump === 'minor') return `${major}.${minor + 1}.0`
  if (bump === 'patch') return `${major}.${minor}.${patch + 1}`
  throw new Error(`Unknown bump "${bump}"`)
}

/**
 * Android's version code: 1.2.3 becomes 1002003. It rises with every version,
 * as long as the minor and patch parts stay under 1000, so this refuses others.
 */
export function versionCode(version) {
  const [major, minor, patch] = parseVersion(version) ?? []
  if (major === undefined) throw new Error(`"${version}" is not X.Y.Z`)
  const code = major * 1_000_000 + minor * 1000 + patch
  if (minor > 999 || patch > 999 || code < 1 || code > 2_100_000_000) {
    throw new Error(`${version} does not fit in an Android version code. Release a bigger bump.`)
  }
  return code
}

/**
 * Which `semver:` label to add to and remove from a pull request. One that a
 * person added stays and replaces this script's; without one, this script's
 * label follows the branch, title and description. `labels` is [{ name, byBot }].
 */
export function labelChange({ branch, title, body, labels = [] }) {
  const current = labels.filter((label) => SEMVER_LABEL.test(label.name.trim()))
  if (current.some((label) => !label.byBot)) {
    return { add: null, remove: current.filter((label) => label.byBot).map((label) => label.name) }
  }
  const wanted = `semver:${decideBump({ branch, title, body }).bump}`
  return {
    add: current.some((label) => label.name === wanted) ? null : wanted,
    remove: current.map((label) => label.name).filter((name) => name !== wanted)
  }
}

const LABELS = {
  'semver:major': { color: 'b60205', description: 'Merging releases a new major version' },
  'semver:minor': { color: '0e8a16', description: 'Merging releases a new minor version' },
  'semver:patch': { color: 'fbca04', description: 'Merging releases a patch version' },
  'semver:none': { color: 'cfd3d7', description: 'Merging releases nothing' }
}

const event = () => JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, 'utf8'))

async function github(method, path, body, accepted = []) {
  const { GITHUB_API_URL = 'https://api.github.com', GITHUB_REPOSITORY, GITHUB_TOKEN } = process.env
  const response = await fetch(`${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}${path}`, {
    method,
    headers: { authorization: `Bearer ${GITHUB_TOKEN}`, accept: 'application/vnd.github+json' },
    body: body && JSON.stringify(body)
  })
  if (!response.ok && !accepted.includes(response.status)) {
    throw new Error(`${method} ${path}: ${response.status} ${await response.text()}`)
  }
  return response.status === 204 ? null : response.json()
}

async function label() {
  const { pull_request: pr } = event()
  const issue = `/issues/${pr.number}`
  // Who added each label last, to tell this script's labels from a person's.
  const addedBy = new Map()
  for (let page = 1; ; page++) {
    const events = await github('GET', `${issue}/events?per_page=100&page=${page}`)
    for (const e of events) if (e.event === 'labeled') addedBy.set(e.label.name, e.actor?.login)
    if (events.length < 100) break
  }
  const labels = await github('GET', `${issue}/labels?per_page=100`)
  const { add, remove } = labelChange({
    branch: pr.head.ref,
    title: pr.title,
    body: pr.body ?? '',
    labels: labels.map(({ name }) => ({ name, byBot: addedBy.get(name) === 'github-actions[bot]' }))
  })
  for (const name of remove) await github('DELETE', `${issue}/labels/${encodeURIComponent(name)}`, undefined, [404])
  if (add) {
    await github('POST', '/labels', { name: add, ...LABELS[add] }, [422]) // 422: it exists already.
    await github('POST', `${issue}/labels`, { labels: [add] })
  }
  console.log(`Added: ${add ?? 'nothing'}. Removed: ${remove.join(', ') || 'nothing'}.`)
}

function version() {
  const git = (...args) => execFileSync('git', args, { encoding: 'utf8' }).split('\n').filter(Boolean)
  const initial = process.env.INITIAL_VERSION || '0.1.0'
  versionCode(initial)

  const { pull_request: pr } = event()
  const { bump, reason } = pr
    ? decideBump({ branch: pr.head.ref, title: pr.title, body: pr.body ?? '', labels: pr.labels.map((l) => l.name) })
    : { bump: process.env.RELEASE_BUMP || 'patch', reason: 'started by hand' }

  const tags = releaseTags(git('tag', '--list'))
  // A commit that is already released is built again under the same version.
  const existing = releaseTags(git('tag', '--points-at', 'HEAD')).at(-1)
  // An old run started again must not publish older code as the newest version.
  const newer = releaseTags(git('tag', '--contains', 'HEAD')).at(-1)
  const next = existing ?? (newer ? null : nextVersion({ bump, tags, initial }))

  if (next) console.log(`Releasing ${next} (${existing ? 'again' : `${bump}: ${reason}`}).`)
  else console.log(newer ? `Nothing to release: ${newer} already has this commit.` : `Nothing to release (${reason}).`)
  const outputs = {
    release: String(Boolean(next)),
    version: next ?? '',
    code: next ? versionCode(next) : '',
    previous: tags.filter((tag) => tag !== next).at(-1) ?? ''
  }
  const lines = Object.entries(outputs).map(([key, value]) => `${key}=${value}\n`)
  if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, lines.join(''))
  else console.log(lines.join(''))
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const commands = { label, version }
  const command = commands[process.argv[2]]
  if (!command) throw new Error('Usage: semver.mjs label|version')
  await command()
}
