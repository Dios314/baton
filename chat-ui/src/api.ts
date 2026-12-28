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
type Entry = {
  type: string
  source: string
  event_id: string
  occurred_at: string
  state: string
  error?: string
  last_run_id?: string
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
export type Draft = {
  execution?: Execution
  text: string
  files: File[]
  agent?: string
  key: string
  thread: string
}
export function draftExecution(session: Session | undefined, draft: Draft) {
  return (
    draft.execution ??
    (!draft.agent || draft.agent === session?.chat_agent ? session?.execution : undefined)
  )
}
export async function submit(project: string, session: Session | undefined, draft: Draft) {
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
  return post<Entry>(root + 'chat', {
    thread_id: draft.thread,
    key: draft.key,
    text: withAttachments(draft.text.trim(), docs),
    agent,
    images,
    execution: draftExecution(session, draft),
  })
}

export function timeline(thread?: Thread) {
  const events = thread?.events ?? []
  const rows = [
    ...events
      .filter((e) => e.type === 'user.message' && e.source === 'chat')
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
