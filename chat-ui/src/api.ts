export type Execution = { model?: string; effort?: string; profile?: string }
export type Agent = { name: string; available: boolean; model?: string; effort?: string }
export type Runtime = { agent: Agent; items: Record<string, Execution & { provider: string }> }
export type Catalog = Agent & {
  models?: { id: string; label?: string; default?: boolean; efforts?: string[] | null }[] | null
  efforts?: string[] | null
}
export type Project = {
  project_id: string
  title: string
  status: string
  agent?: string
  profile_agent?: string
}
export type Session = {
  project_id: string
  thread_id: string
  title: string
  updated_at: string
  turns: number
  chat_agent: string
  state: string
  agent?: string
  model?: string
  effort?: string
  execution?: Execution
}
export type Attachment = {
  name: string
  id: string
  bytes: number
  paths: string[]
  encoding: 'utf8' | 'base64'
}
export type Artifact = { path: string; bytes: number; source: string; sha256: string; revision: number }
export type Entry = {
  project_id?: string
  thread_id?: string
  chat_agent?: string
  execution?: Execution
  type: string
  source: string
  event_id: string
  occurred_at: string
  state: string
  error?: string
  last_run_id?: string
  steer_run_id?: string
  attempts?: number
  payload: { text?: string }
  images?: { id: string; name: string; bytes: number }[]
}
export type Choice = { id: string; text?: string; selected?: string[] }
export type Question = {
  question_id: string
  question_rev: number
  state: string
  asked_at: string
  reply?: { answers: Choice[] }
  request: {
    context: string
    questions: {
      id: string
      title: string
      type: 'single' | 'multiple' | 'text'
      description?: string
      required: boolean
      allow_other?: boolean
      options?: { id: string; label: string; description?: string }[]
    }[]
  }
}
type Message = {
  notification_id: string
  at: string
  text: string
  agent?: string
  event_id?: string
  kind: string
}
export type Thread = {
  thread_id?: string
  active_chat_run_id?: string
  chat_queue?: Entry[] | null
  events?: Entry[] | null
  messages?: Message[] | null
  questions?: Question[] | null
}
const agents: Record<string, string> = {
  codex: 'Codex',
  claude: 'Claude Code',
  codebuddy: 'CodeBuddy',
  qodercli: 'Qoder CLI',
  agy: 'Antigravity',
}
export const agentName = (name?: string) =>
  name && Object.hasOwn(agents, name) ? agents[name] : name || 'Agent'
export const titleOf = (session: Session) => session.title.split(' [Baton 附件 · v1]')[0]
export const busy = (session?: Session) => session?.state === 'running' || session?.state === 'pending'
export const timeOf = (time: string) =>
  new Date(time).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch('/api/' + path, { cache: 'no-store', ...init })
  if (!response.ok) {
    const detail = await response.json().catch(() => ({}))
    throw new Error(detail?.error || `请求失败（${response.status}）`)
  }
  return response.json()
}
export const post = <T>(path: string, body: unknown) =>
  api<T>(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
export const projectPath = (id: string) => `projects/${encodeURIComponent(id)}/`
export const threadKey = (project: string, thread: string) => ['chat', project, 'thread', thread]
function belongs(e: Entry, project: string, id: string) {
  return (!e.thread_id || e.thread_id === id) && (!e.project_id || e.project_id === project)
}
export async function getThread(project: string, id: string, signal: AbortSignal) {
  const thread = await api<Thread>(projectPath(project) + 'threads/' + encodeURIComponent(id), {
    signal,
  })
  if (thread.thread_id && thread.thread_id !== id) throw Error('返回的会话不匹配，请刷新')
  const matches = (e: Entry) => belongs(e, project, id)
  return {
    ...thread,
    events: thread.events?.filter(matches),
    chat_queue: thread.chat_queue?.filter(matches),
  }
}
export const isPicture = (file: File) => /^image\/(png|jpeg|gif|webp)$/.test(file.type)
export const fileURL = (project: string, attachment: Attachment) =>
  '/api/' +
  projectPath(project) +
  'attachments?' +
  new URLSearchParams({ id: attachment.id, name: attachment.name })

// The daemon stores text and images on a chat event. Keep portable references to
// other project files in its text, so the same message works in the CLI and TUI.
const boundary = '\n\n[Baton 附件 · v1]\n'
const note = '以下为项目文件。utf8 可直接读取，base64 按 paths 顺序拼接后解码。'
export function withAttachments(text: string, files: Attachment[]) {
  if (!files.length) return text
  return (
    (text || '请查看附件 ' + files.map((f) => f.name).join('、')) +
    boundary +
    note +
    '\n' +
    JSON.stringify(files)
  )
}
export function splitAttachments(input: string): { text: string; files: Attachment[] } {
  const at = input.lastIndexOf(boundary + note + '\n')
  if (at >= 0) {
    try {
      const files = JSON.parse(input.slice(at + boundary.length + note.length + 1))
      if (
        Array.isArray(files) &&
        files.length > 0 &&
        files.length <= 8 &&
        files.every(
          (f) =>
            typeof f?.id === 'string' &&
            typeof f.name === 'string' &&
            Number.isSafeInteger(f.bytes) &&
            Array.isArray(f.paths) &&
            f.paths.every((p: unknown) => typeof p === 'string' && /^inputs\/[\w.-]+$/.test(p)) &&
            ['utf8', 'base64'].includes(f.encoding),
        )
      )
        return { text: input.slice(0, at), files }
    } catch {
      /* A literal marker in ordinary prose is just text. */
    }
  }
  return { text: input, files: [] }
}
type ChatInput = {
  thread_id: string
  key: string
  text: string
  agent: string
  images: string[]
  execution?: Execution
  steer_run_id?: string
}
export type Draft = {
  execution?: Execution
  text: string
  files: File[]
  agent?: string
  key: string
  thread: string
  mode?: 'steer' | 'later'
  retry?: ChatInput
}
// The session summary follows the latest message, which can already be queued
// for a different model. Use the claimed event's selection while it is visible.
export function activeSession(session: Session | undefined, thread?: Thread) {
  if (!session || !thread?.active_chat_run_id) return session
  const event = thread.events?.find(
    (e) => e.state === 'claimed' && e.last_run_id === thread.active_chat_run_id,
  )
  return event?.chat_agent
    ? { ...session, chat_agent: event.chat_agent, execution: event.execution }
    : session
}
export function draftExecution(session: Session | undefined, draft: Draft) {
  if (draft.retry) return draft.retry.execution
  return (
    draft.execution ??
    (!draft.agent || draft.agent === session?.chat_agent ? session?.execution : undefined)
  )
}
export function steerRestriction(session: Session, draft: Draft) {
  if (draft.files.length || splitAttachments(draft.text).files.length)
    return '含附件的消息将在当前回复结束后发送'
  const execution = draftExecution(session, draft)
  if (
    (draft.agent ?? session.chat_agent) !== session.chat_agent ||
    execution?.model !== session.execution?.model ||
    execution?.profile !== session.execution?.profile ||
    execution?.effort !== session.execution?.effort
  )
    return '切换 Agent、模型或思考强度后，消息将在当前回复结束后发送'
}

async function prepareChat(
  project: string,
  session: Session | undefined,
  draft: Draft,
  runId?: string,
): Promise<ChatInput> {
  const root = projectPath(project)
  const images: string[] = []
  const docs: Attachment[] = []
  // Project file writes use an optimistic revision. Submit them in order.
  for (const file of draft.files) {
    const picture = isPicture(file)
    const target = picture ? 'images' : 'attachments'
    const stored = await api<Attachment>(root + target + '?name=' + encodeURIComponent(file.name), {
      method: 'POST',
      body: file,
    })
    if (picture) images.push(stored.id)
    else docs.push(stored)
  }
  const agent = draft.agent ?? session?.chat_agent ?? 'default'
  return {
    thread_id: draft.thread,
    key: draft.key,
    text: withAttachments(draft.text.trim(), docs),
    agent,
    images,
    execution: draftExecution(session, draft),
    steer_run_id:
      runId && session && draft.mode !== 'later' && !steerRestriction(session, draft)
        ? runId
        : undefined,
  }
}

// A failed POST may already have been accepted. Keep its complete body, even
// if polling changes the current run or session defaults before the retry.
export class ChatSendError extends Error {
  input: ChatInput
  constructor(input: ChatInput, cause: unknown) {
    super(cause instanceof Error ? cause.message : '发送失败', { cause })
    this.input = input
  }
}
export async function submit(
  project: string,
  session: Session | undefined,
  draft: Draft,
  runId?: string,
) {
  if (session && (session.thread_id !== draft.thread || session.project_id !== project))
    throw Error('会话已切换，请重新发送')
  const input = draft.retry ?? (await prepareChat(project, session, draft, runId))
  if (input.thread_id !== draft.thread || input.key !== draft.key) throw Error('请核对重试消息')
  try {
    return await post<Entry>(projectPath(project) + 'chat', input)
  } catch (error) {
    throw new ChatSendError(input, error)
  }
}

const isChat = (e: Entry) => e.type === 'user.message' && e.source === 'chat'
export const editable = (e: Entry) => isChat(e) && e.state === 'pending' && !e.last_run_id && !e.attempts
export function chatQueue(thread?: Thread) {
  // The queue also contains entries outside the 30-event history window.
  // Keep the server order, but never offer actions on an already claimed event.
  const entries = new Map<string, Entry>()
  const history = new Map(thread?.events?.map((e) => [e.event_id, e]))
  for (const event of thread?.chat_queue ?? []) {
    const current = history.get(event.event_id)
    if (!event.event_id || !isChat(event) || event.state !== 'pending') continue
    if (current && (!isChat(current) || current.state !== 'pending')) continue
    entries.set(event.event_id, current && !editable(current) ? current : event)
  }
  return [...entries.values()]
}

export type QueueAction =
  { action: 'edit'; text: string } | { action: 'now'; run_id: string } | { action: 'cancel' }

export function updateQueue(
  project: string,
  id: string,
  thread: Thread | undefined,
  event: Entry,
  change: QueueAction,
) {
  const current = chatQueue(thread).find((e) => e.event_id === event.event_id)
  if (
    !current ||
    (thread?.thread_id && thread.thread_id !== id) ||
    !belongs(current, project, id) ||
    !belongs(event, project, id) ||
    !editable(current) ||
    !editable(event) ||
    current.payload.text !== event.payload.text
  )
    throw Error('排队消息已变更或开始处理，请核对后重试')
  if (change.action === 'now' && (!change.run_id || change.run_id !== thread?.active_chat_run_id))
    throw Error('当前回复已结束或切换，请重新确认')
  if (change.action === 'edit') {
    const { files } = splitAttachments(current.payload.text || '')
    if (!change.text.trim() && !files.length && !current.images?.length) throw Error('消息不能为空')
    // Images stay on the event. File references are part of the text itself.
    change = { action: 'edit', text: withAttachments(change.text, files) }
  }
  return post<Entry>(projectPath(project) + 'chat/queue', {
    thread_id: id,
    event_id: current.event_id,
    ...change,
  })
}

export function timeline(thread?: Thread) {
  const events = thread?.events ?? []
  const queued = new Set(chatQueue(thread).map((e) => e.event_id))
  const rows = [
    ...events
      .filter(
        (e) =>
          isChat(e) &&
          !queued.has(e.event_id) &&
          e.state !== 'cancelled' &&
          e.state !== 'suppressed' &&
          e.state !== 'withdrawn',
      )
      .map((event) => ({ type: 'user' as const, at: event.occurred_at, key: event.event_id, event })),
    ...(thread?.messages ?? [])
      .filter((m) => m.kind === 'message')
      .map((message) => ({
        type: 'agent' as const,
        at: message.at,
        key: message.notification_id,
        message,
        run: events.find((e) => e.event_id === message.event_id)?.last_run_id,
      })),
    ...(thread?.questions ?? []).map((question) => ({
      type: 'question' as const,
      at: question.asked_at,
      key: question.question_id,
      question,
    })),
  ]
  return rows.sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
}
export function artifactsIn(thread: Thread | undefined, artifacts: Artifact[]) {
  const runs = new Set(thread?.events?.map((e) => e.last_run_id).filter(Boolean))
  return artifacts.filter((f) => runs.has(f.source))
}
