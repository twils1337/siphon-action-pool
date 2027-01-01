import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { decideBump, labelChange, nextVersion, releaseTags, versionCode } from '../templates/scripts/semver.mjs'

const script = fileURLToPath(new URL('../templates/scripts/semver.mjs', import.meta.url))
const bump = (branch, rest = {}) => decideBump({ branch, ...rest }).bump

test('the branch prefix decides the bump', () => {
  assert.equal(bump('feat/x'), 'minor')
  assert.equal(bump('Feature/x/y'), 'minor')
  assert.equal(bump('breaking/x'), 'major')
  for (const branch of ['fix/x', 'chore/x', 'unknown/x', 'constructor/x', 'no-prefix', 'dependabot/gradle/x']) {
    assert.equal(bump(branch), 'patch', branch)
  }
  for (const branch of ['docs/x', 'ci/x', 'test/x', 'tests/x', 'siphon/review-1', 'dependabot/github_actions/x-1']) {
    assert.equal(bump(branch), 'none', branch)
  }
})

test('breaking markers override the prefix, and a label overrides everything', () => {
  assert.equal(bump('feat!/x'), 'major')
  assert.equal(bump('fix/x', { title: 'fix(core)!: y' }), 'major')
  assert.equal(bump('fix/x', { body: 'text\nBREAKING CHANGE: y' }), 'major')
  assert.equal(bump('feat!/x', { labels: ['bug', 'semver:none'] }), 'none')
  assert.equal(bump('docs/x', { labels: ['semver: minor'] }), 'minor')
})

test('versions follow the latest stable tag', () => {
  const tags = ['0.2.0', '0.10.1', 'v9.0.0', '1.0.0-beta.1', '0.9.9', 'note']
  const next = (bump, list = tags) => nextVersion({ bump, tags: list, initial: '0.1.0' })
  assert.deepEqual(releaseTags(tags), ['0.2.0', '0.9.9', '0.10.1'])
  assert.deepEqual(['patch', 'minor', 'major', 'none'].map((b) => next(b)), ['0.10.2', '0.11.0', '1.0.0', null])
  assert.equal(next('major', []), '0.1.0')
  assert.throws(() => next('huge'))
})

test('version codes rise with versions', () => {
  const codes = ['0.0.1', '0.1.0', '0.1.1', '0.999.999', '1.0.0', '1.2.3', '2.0.0'].map(versionCode)
  assert.deepEqual(codes, [...codes].sort((a, b) => a - b))
  assert.equal(codes[5], 1002003)
  for (const version of ['0.0.0', '1.0.1000', '1.1000.0', '2101.0.0', '1.0']) assert.throws(() => versionCode(version))
})

test('labels follow the pull request unless a person picked one', () => {
  const bot = (name) => [{ name, byBot: true }]
  assert.deepEqual(labelChange({ branch: 'feat/x' }), { add: 'semver:minor', remove: [] })
  assert.deepEqual(labelChange({ branch: 'feat/x', labels: bot('semver:minor') }), { add: null, remove: [] })
  assert.deepEqual(labelChange({ branch: 'feat/x', title: 'feat!: y', labels: bot('semver:minor') }), {
    add: 'semver:major',
    remove: ['semver:minor']
  })
  const person = [{ name: 'semver:patch', byBot: false }]
  assert.deepEqual(labelChange({ branch: 'feat/x', labels: person }), { add: null, remove: [] })
  assert.deepEqual(labelChange({ branch: 'feat/x', labels: [...bot('semver:minor'), ...person] }), {
    add: null,
    remove: ['semver:minor']
  })
})

test('the version command reads the event and the tags', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'semver-'))
  t.after(() => rmSync(dir, { recursive: true }))
  const git = (...args) => execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.test', ...args], { cwd: dir })
  const commit = () => git('commit', '-q', '--allow-empty', '-m', 'x')
  const run = (branch, env = {}) => {
    const event = branch ? { pull_request: { title: 'x', body: null, labels: [], head: { ref: branch } } } : {}
    writeFileSync(join(dir, 'event'), JSON.stringify(event))
    writeFileSync(join(dir, 'output'), '')
    const files = { GITHUB_EVENT_PATH: join(dir, 'event'), GITHUB_OUTPUT: join(dir, 'output') }
    execFileSync('node', [script, 'version'], { cwd: dir, env: { ...process.env, ...files, ...env } })
    return readFileSync(join(dir, 'output'), 'utf8').trim().split('\n').map((line) => line.split('=')[1])
  }
  git('init', '-q')
  commit()
  assert.deepEqual(run('fix/x', { INITIAL_VERSION: '1.0.0' }), ['true', '1.0.0', '1000000', ''])
  git('tag', '0.1.0')
  assert.deepEqual(run('feat/x'), ['true', '0.1.0', '1000', '']) // Released already: built again.
  commit()
  assert.deepEqual(run('feat/x'), ['true', '0.2.0', '2000', '0.1.0'])
  assert.deepEqual(run('docs/x'), ['false', '', '', '0.1.0'])
  assert.deepEqual(run(null, { RELEASE_BUMP: 'major' }), ['true', '1.0.0', '1000000', '0.1.0'])
  commit()
  git('tag', '0.2.0')
  git('checkout', '-q', 'HEAD~1')
  assert.deepEqual(run('feat/x'), ['false', '', '', '0.2.0']) // An old run: 0.2.0 has this commit.
})
