import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  agentName,
  artifactsIn,
  fileURL,
  projectPath,
  splitAttachments,
  submit,
  timeline,
  titleOf,
  withAttachments,
  type Attachment,
  type Artifact,
  type Session,
  type Thread,
} from '../src/api.ts'

const file: Attachment = {
  id: 'sample-1',
  name: '清单 + 1.txt',
  paths: ['inputs/chat-1.txt'],
  bytes: 9,
  encoding: 'utf8',
}
test('portable references preserve the original text and Unicode filenames', () => {
  const text = '请核实 [Baton 附件 · v1]\n下方的报价'
  assert.equal(withAttachments(text, []), text)
  const serialized = withAttachments(text, [file])
  assert.deepEqual(splitAttachments(serialized), { text, files: [file] })
  assert.equal(splitAttachments(withAttachments('', [file])).files[0].name, file.name)
  for (const invalid of [serialized + '?', serialized.replace('inputs/chat-1.txt', '../other'), text]) {
    assert.deepEqual(splitAttachments(invalid), { text: invalid, files: [] })
  }
  const link = new URL(fileURL('p', file), 'http://example.test/')
  assert.equal(link.pathname, '/api/projects/p/attachments')
  assert.equal(link.searchParams.get('name'), file.name)
  assert.equal(projectPath('foo/bar'), 'projects/foo%2Fbar/')
  assert.equal(titleOf({ title: '摘要 [Baton 附件 · v1] 以下为项目文件' } as Session), '摘要')
  assert.equal(agentName('constructor'), 'constructor')
})

test('only chat events and visible messages enter the history, with their matching run', () => {
  const event = (id: string) => ({
    event_id: id,
    source: 'chat',
    type: 'user.message',
    state: 'consumed',
    payload: { text: id },
    occurred_at: '2026-12-15T00:00:01Z',
    last_run_id: 'r1',
  })
  const message = (kind: string) => ({
    kind,
    at: '2026-12-15T00:00:02Z',
    event_id: 'e',
    notification_id: 'n',
    text: 'ok',
  })
  const thread: Thread = {
    events: [{ ...event('trigger'), source: 'system', last_run_id: undefined }, event('e')],
    messages: [message('question'), message('message')],
  }
  const rows = timeline(thread)
  assert.deepEqual(
    rows.map((r) => r.key),
    ['e', 'n'],
  )
  assert.equal(rows[1].type === 'agent' && rows[1].run, 'r1')
  const artifact = (source: string) => ({
    path: 'artifacts/test',
    bytes: 5,
    revision: 1,
    sha256: '1',
    source,
  })
  const files: Artifact[] = [artifact('r1'), artifact('unrelated'), artifact('user')]
  assert.deepEqual(artifactsIn(thread, files), [files[0]])
  assert.deepEqual(artifactsIn(undefined, files), [])
  assert.deepEqual(timeline({ events: null, messages: null, questions: null }), [])
})

test('resuming preserves overrides, switching provider clears them, partial uploads never send', async (t) => {
  const calls: string[] = []
  const requests: Record<string, unknown>[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push(url)
    if (url.includes('attachments')) return Response.json({ error: 'retry' }, { status: 409 })
    if (url.endsWith('/chat')) requests.push(JSON.parse(String(init.body)))
    return Response.json({ id: 'image' })
  })
  const draft = {
    text: 'hello',
    thread: 'review',
    key: 'retry',
    files: [new File(['img'], 'img.png', { type: 'image/png' })],
  }
  const session = { chat_agent: 'codex', execution: { model: 'dev', effort: 'high' } } as Session
  await submit('p', session, draft)
  assert.deepEqual(calls, ['/api/projects/p/images?name=img.png', '/api/projects/p/chat'])
  assert.deepEqual(requests[0], {
    text: 'hello',
    thread_id: 'review',
    agent: 'codex',
    key: 'retry',
    images: ['image'],
    execution: session.execution,
  })
  await submit('p', session, { ...draft, key: 'switch', agent: 'claude' })
  assert.equal(requests[1].execution, undefined)
  await assert.rejects(submit('p', session, { ...draft, files: [new File(['hi'], 'a.txt')] }), /retry/)
  assert.equal(requests.length, 2)
  await submit('p', session, { ...draft, execution: {} })
  assert.deepEqual(requests[2].execution, {})
})
