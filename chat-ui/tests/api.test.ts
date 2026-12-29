import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  activeSession,
  agentName,
  artifactsIn,
  ChatSendError,
  chatQueue,
  fileURL,
  getThread,
  projectPath,
  splitAttachments,
  submit,
  timeline,
  titleOf,
  updateQueue,
  withAttachments,
  type Attachment,
  type Artifact,
  type Draft,
  type Entry,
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
  const session = {
    project_id: 'p',
    thread_id: 'review',
    chat_agent: 'codex',
    execution: { model: 'dev', effort: 'high' },
  } as Session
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

const session: Session = {
  project_id: 'p',
  thread_id: 'review',
  title: '评审',
  chat_agent: 'codex',
  state: 'pending',
  execution: { model: 'dev', effort: 'high' },
  updated_at: '2026-12-15T00:00:00Z',
  turns: 2,
}
const queued: Entry = {
  project_id: 'p',
  thread_id: 'review',
  event_id: 'e1',
  type: 'user.message',
  source: 'chat',
  state: 'pending',
  occurred_at: session.updated_at,
  payload: { text: withAttachments('原文', [file]) },
  images: [{ id: 'img', name: '图.png', bytes: 34 }],
}

test('queue includes older messages once, excludes claimed and foreign events, and yields to history', async (t) => {
  const pending = { ...queued, event_id: 'e2', steer_run_id: 'r1' }
  const claimed = {
    ...queued,
    event_id: 'start',
    state: 'claimed',
    last_run_id: 'r1',
    chat_agent: 'claude',
  }
  const thread: Thread = {
    thread_id: 'review',
    active_chat_run_id: 'r1',
    chat_queue: [
      queued,
      pending,
      pending,
      { ...claimed, state: 'pending' },
      { ...queued, event_id: 'e3', thread_id: 'other' },
      { ...queued, event_id: 'e4', project_id: 'other' },
    ],
    events: [pending, claimed, { ...queued, state: 'cancelled', event_id: 'cancelled' }],
  }
  t.mock.method(globalThis, 'fetch', async () => Response.json(thread))
  const loaded = await getThread('p', 'review', new AbortController().signal)
  assert.deepEqual(chatQueue(loaded), [queued, pending])
  assert.deepEqual(
    timeline(loaded).map((row) => row.key),
    ['start'],
  )
  assert.equal(activeSession(session, loaded)?.chat_agent, 'claude')
  assert.equal(activeSession(session, loaded)?.execution, undefined)
  assert.equal(activeSession(session, { events: [claimed] }), session)
  loaded.events = [claimed, { ...pending, state: 'consumed', last_run_id: 'r1' }]
  assert.deepEqual(chatQueue(loaded), [queued])
  assert.deepEqual(
    timeline(loaded).map((row) => row.key),
    ['start', 'e2'],
  )
  await assert.rejects(getThread('p', 'other', new AbortController().signal), /会话不匹配/)
})

test('only plain text with unchanged settings steers, and a retry pins the original request', async (t) => {
  const calls: Record<string, unknown>[] = []
  let uploads = 0
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (url.includes('images?')) return Response.json({ id: 'img-' + ++uploads })
    calls.push(JSON.parse(String(init.body)))
    if (calls.length === 1 || calls.length === 3) throw Error('断线')
    return Response.json(queued)
  })
  const draft: Draft = { key: 'k', text: '插话', files: [], thread: 'review' }
  async function retry(data: Draft) {
    const error = await submit('p', session, data, 'r1').catch((e) => e)
    assert.ok(error instanceof ChatSendError)
    await submit('p', { ...session, chat_agent: 'claude' }, { ...data, retry: error.input }, 'r2')
    assert.deepEqual(calls.at(-1), calls.at(-2))
  }
  await retry(draft)
  assert.equal(calls[0].steer_run_id, 'r1')
  await retry({ ...draft, key: 'image', files: [new File(['hi'], 'a.png', { type: 'image/png' })] })
  assert.equal(uploads, 1)
  await submit('p', session, { ...draft, key: 'idle' })
  for (const patch of [
    { mode: 'later' as const },
    { agent: 'claude' },
    { execution: { model: 'different' } },
    { execution: { ...session.execution, effort: 'low' } },
    { execution: { ...session.execution, profile: 'dev' } },
    { text: withAttachments('有附件', [file]) },
  ])
    await submit('p', session, { ...draft, key: String(calls.length), ...patch }, 'r1')
  for (const body of calls.slice(2)) assert.ok(!('steer_run_id' in body))
  await assert.rejects(submit('p', session, { ...draft, thread: 'other' }, 'r1'), /会话已切换/)
})

test('queue actions preserve attachments and refuse stale run, claimed and cross-thread requests', async (t) => {
  const requests: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, '/api/projects/p/chat/queue')
    assert.equal(init.method, 'POST')
    requests.push(JSON.parse(String(init.body)))
    return Response.json(queued)
  })
  const thread = { thread_id: 'review', active_chat_run_id: 'run', chat_queue: [queued] }
  const target = { thread_id: 'review', event_id: 'e1' }
  await updateQueue('p', 'review', thread, queued, { action: 'edit', text: '新版\n全文' })
  await updateQueue('p', 'review', thread, queued, { action: 'now', run_id: 'run' })
  const cancel = { action: 'cancel' } as const
  await updateQueue('p', 'review', thread, queued, cancel)
  for (const run_id of ['', 'stale'])
    assert.throws(() => updateQueue('p', 'review', thread, queued, { action: 'now', run_id }))
  for (const patch of [
    { state: 'claimed' },
    { attempts: 1 },
    { last_run_id: 'r0' },
    { thread_id: 'other' },
    { project_id: 'elsewhere' },
    { payload: { text: '已修改' } },
  ]) {
    const updated = { ...thread, chat_queue: [{ ...queued, ...patch }] }
    assert.throws(() => updateQueue('p', 'review', updated, queued, cancel))
  }
  assert.throws(() => updateQueue('p', 'other', thread, queued, cancel))
  assert.deepEqual(requests, [
    { ...target, action: 'edit', text: withAttachments('新版\n全文', [file]) },
    { ...target, action: 'now', run_id: 'run' },
    { ...target, action: 'cancel' },
  ])
})
