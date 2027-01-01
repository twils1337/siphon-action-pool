import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const script = fileURLToPath(new URL('../.github/scripts/action-semver.mjs', import.meta.url))

test('action-semver counts v tags with the semver rules', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'action-semver-'))
  t.after(() => rmSync(dir, { recursive: true }))
  const git = (...args) => execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.test', ...args], { cwd: dir })
  const commit = () => git('commit', '-q', '--allow-empty', '-m', 'x')
  const run = (ref, labels = []) => {
    const event = { pull_request: { title: 'x', body: null, labels: labels.map((name) => ({ name })), head: { ref } } }
    writeFileSync(join(dir, 'event'), JSON.stringify(event))
    writeFileSync(join(dir, 'output'), '')
    const env = { ...process.env, GITHUB_EVENT_PATH: join(dir, 'event'), GITHUB_OUTPUT: join(dir, 'output') }
    execFileSync('node', [script], { cwd: dir, env })
    return readFileSync(join(dir, 'output'), 'utf8').trim().split('\n').map((line) => line.split('=')[1])
  }
  git('init', '-q')
  commit()
  git('tag', '9.0.0') // Not a v tag, so it doesn't count.
  assert.deepEqual(run('fix/x'), ['v1.0.0', ''])
  git('tag', 'v1.0.0')
  git('tag', 'v1')
  assert.deepEqual(run('feat/x'), ['v1.0.0', '']) // Released already.
  commit()
  assert.deepEqual(run('feat/x'), ['v1.1.0', 'v1.0.0'])
  assert.deepEqual(run('fix/x'), ['v1.0.1', 'v1.0.0'])
  assert.deepEqual(run('ci/x'), ['', 'v1.0.0'])
  assert.deepEqual(run('ci/x', ['semver:major']), ['v2.0.0', 'v1.0.0'])
  commit()
  git('tag', 'v1.1.0')
  git('checkout', '-q', 'HEAD~1')
  assert.deepEqual(run('feat/x'), ['', 'v1.1.0']) // v1.1.0 has this commit.
})
