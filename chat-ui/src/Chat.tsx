import { useEffect, useRef, useState, useMemo } from 'react'
import { Alert, Button, Drawer, Grid, Result, Skeleton, Tooltip } from 'antd'
import type { SenderRef } from '@ant-design/x/es/sender'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, Files, PanelLeftOpen } from 'lucide-react'
import {
  agentName,
  activeSession,
  draftExecution,
  type Runtime,
  api,
  artifactsIn,
  busy,
  getThread,
  projectPath,
  threadKey,
  titleOf,
  type Agent,
  type Artifact,
  type Draft,
  type Project,
  type Session,
} from './api'
import { AgentIcon } from './Icons'
import { Sidebar } from './Sidebar'
import { Composer, fresh } from './Composer'
import { Timeline, Welcome } from './Timeline'
import { Artifacts, CopyButton } from './Files'

type Health = { chat_sessions: boolean; chat: boolean; agents: Agent[]; agent: string }
function readLocation() {
  const params = new URLSearchParams(location.search)
  return { project: params.get('project'), session: params.get('session') }
}

export function Chat() {
  const [route, setRoute] = useState(readLocation)
  const [collapsed, setCollapsed] = useState(false)
  const [drawer, setDrawer] = useState(false)
  const [artifacts, setArtifacts] = useState(false)
  const desktop = Grid.useBreakpoint().md
  const input = useRef<SenderRef>(null)
  const client = useQueryClient()
  const [drafts, setDrafts] = useState<Record<string, Draft>>({})

  useEffect(() => {
    const back = () => {
      setRoute(readLocation())
      setDrawer(false)
      setArtifacts(false)
    }
    window.addEventListener('popstate', back)
    return () => window.removeEventListener('popstate', back)
  }, [])
  // No session parameter selects the latest thread. An empty one is a new chat.
  function navigate(project: string, session?: string, replace = false) {
    const params = new URLSearchParams({ project })
    if (session !== undefined) params.set('session', session)
    if (location.search !== '?' + params) {
      if (replace) history.replaceState(null, '', '?' + params)
      else history.pushState(null, '', '?' + params)
      setRoute(readLocation())
    }
    if (!replace) {
      setDrawer(false)
      setArtifacts(false)
    }
  }
  const health = useQuery({
    queryKey: ['health'],
    queryFn: () => api<Health>('health'),
    refetchInterval: 30000,
  })
  const available = !!(health.data?.chat && health.data.chat_sessions)
  const projects = useQuery({
    queryKey: ['projects'],
    queryFn: () => api<Project[]>('projects'),
    enabled: available,
    refetchInterval: 30000,
  })
  const recent = useQuery({
    queryKey: ['recent'],
    queryFn: () => api<Session[]>('chat/sessions'),
    enabled: available && !route.project,
    staleTime: Infinity,
  })
  const list = projects.data || []
  const selected = route.project
    ? list.find((p) => p.project_id === route.project)
    : recent.isPending
      ? undefined
      : list.find((p) => p.project_id === recent.data?.[0]?.project_id) || list[0]
  const project = selected && { ...selected, agent: selected.agent || health.data?.agent }
  const id = project?.project_id || ''
  const root = projectPath(id)
  const sessions = useQuery({
    queryKey: ['chat', id, 'sessions'],
    queryFn: () => api<Session[]>(root + 'chat/sessions'),
    enabled: !!id,
    refetchInterval: (q) => (q.state.data?.some(busy) ? 1200 : 6500),
  })
  const current = route.session ?? sessions.data?.[0]?.thread_id
  const summary = sessions.data?.find((s) => s.thread_id === current)
  const thread = useQuery({
    queryKey: threadKey(id, current || ''),
    queryFn: ({ signal }) => getThread(id, current!, signal),
    enabled: !!summary,
    refetchInterval: (q) =>
      q.state.data?.active_chat_run_id || q.state.data?.chat_queue?.length || busy(summary)
        ? 1200
        : 9000,
  })
  const session = activeSession(summary, thread.data)
  const docs = useQuery({
    queryKey: ['chat', id, 'files'],
    queryFn: () => api<Artifact[]>(root + 'files'),
    enabled: !!id,
    refetchInterval: thread.data?.active_chat_run_id || busy(session) ? 2000 : 15000,
  })
  const files = (docs.data || [])
    .filter((f) => f.path.startsWith('artifacts/'))
    .sort((a, b) => b.revision - a.revision)
  const mine = artifactsIn(thread.data, files)
  const title = session ? titleOf(session) : '新会话'

  useEffect(() => {
    if (id && sessions.data && (!route.project || route.session === null))
      navigate(id, current || '', true)
  }, [id, current, route, sessions.data])
  useEffect(() => {
    document.title = project ? title + ' · ' + project.title + ' · Baton' : 'Baton · 对话'
  }, [project?.title, title])
  useEffect(() => {
    if (!session || busy(session)) return
    void thread.refetch()
    void docs.refetch()
  }, [id, current, session?.updated_at, session?.state])

  const scope = id + '/' + (current || '')
  const empty = useMemo(() => fresh(current), [scope])
  const draft = drafts[scope] || empty
  const selection = draft.retry?.agent ?? draft.agent ?? session?.chat_agent ?? 'default'
  const runtime = useQuery({
    queryKey: ['chat', id, 'executions'],
    queryFn: () => api<Runtime>(root + 'runtime/executions'),
    enabled: !!id,
    refetchInterval: 30000,
    retry: false,
  }).data
  const execution = draftExecution(session, draft)
  const profile = execution?.profile ? runtime?.items?.[execution.profile] : undefined
  const inherited = profile?.provider || runtime?.agent.name || project?.profile_agent || project?.agent
  const nextAgent = selection === 'default' ? inherited : selection
  const defaults =
    nextAgent === inherited
      ? (profile ?? runtime?.agent)
      : health.data?.agents.find((a) => a.name === nextAgent)
  function update(value: Draft) {
    setDrafts((prev) => {
      if (value.retry && prev[scope]?.key !== value.key) return prev
      return { ...prev, [scope]: value }
    })
  }
  function sent(value: Draft) {
    setDrafts((prev) => {
      const next = { ...prev }
      if (prev[scope]?.key === value.key) delete next[scope]
      return next
    })
    const active = readLocation()
    if (active.project === id && active.session === '' && !current) navigate(id, value.thread, true)
  }
  const error = health.error || projects.error || sessions.error || thread.error
  const refresh = () => void client.invalidateQueries({ queryKey: ['chat', id] })
  const side = (
    <Sidebar
      key={id}
      projects={list}
      project={project}
      sessions={(sessions.data || []).map((s) =>
        s.thread_id === current && thread.data?.active_chat_run_id ? { ...s, state: 'running' } : s,
      )}
      active={current}
      loading={sessions.isLoading}
      choose={(p) => navigate(p)}
      switchTo={(s) => {
        navigate(id, s)
        if (!s) requestAnimationFrame(() => input.current?.focus())
      }}
      close={() => (desktop ? setCollapsed(true) : setDrawer(false))}
    />
  )
  if (!health.data || !available || !projects.data) {
    if (error || (health.data && !available))
      return (
        <Result
          status="warning"
          title={error ? '无法连接 Baton' : '当前服务未开启 Chat'}
          subTitle="请确认本机 batond 正在运行，并使用启用 Agent 的 API 地址。"
          extra={<Button onClick={() => location.reload()}>重新连接</Button>}
        />
      )
    return (
      <div className="loading">
        <Skeleton active />
      </div>
    )
  }
  return (
    <div className="chat">
      {desktop ? (
        !collapsed && side
      ) : (
        <Drawer
          open={drawer}
          placement="left"
          size="min(var(--rail), 100vw)"
          closable={false}
          onClose={() => setDrawer(false)}
          styles={{ body: { padding: 0 } }}
        >
          {side}
        </Drawer>
      )}
      <main>
        <header className="topbar">
          {(!desktop || collapsed) && (
            <Button
              type="text"
              aria-label="展开侧栏"
              icon={<PanelLeftOpen size={18} />}
              onClick={() => (desktop ? setCollapsed(false) : setDrawer(true))}
            />
          )}
          <div className="trail">
            {project && (
              <span className="context">
                <AgentIcon name={nextAgent} size={20} />
                <span>{desktop && !collapsed ? agentName(nextAgent) : project.title}</span>
                <ChevronRight size={14} />
              </span>
            )}
            <strong title={title}>{title}</strong>
          </div>
          {session && <CopyButton text={location.href} label="复制会话链接" link />}
          {project && (
            <Tooltip title="查看产物">
              <Button
                aria-label="查看产物"
                className="open-artifacts"
                type="text"
                icon={<Files size={16} />}
                onClick={() => {
                  setArtifacts(true)
                  void docs.refetch()
                }}
              >
                产物{files.length > 0 && <span className="file-count">{files.length}</span>}
              </Button>
            </Tooltip>
          )}
        </header>
        {error && (
          <Alert
            type="error"
            showIcon
            title={error.message}
            action={
              <Button size="small" onClick={() => void client.invalidateQueries()}>
                重试
              </Button>
            }
          />
        )}
        {!project ? (
          recent.isLoading ? (
            <Skeleton active />
          ) : (
            <Result
              title={route.project ? '项目不存在' : '选择或新建一个项目'}
              extra={
                <Button onClick={() => (desktop ? setCollapsed(false) : setDrawer(true))}>
                  查看项目
                </Button>
              }
            />
          )
        ) : sessions.isPending || (session && thread.isPending) ? (
          <div className="loading">
            <Skeleton active />
          </div>
        ) : current && !session ? (
          <Result
            title="在这个项目中找不到会话"
            extra={<Button onClick={() => navigate(id, '')}>开始新会话</Button>}
          />
        ) : (
          <>
            {session && thread.data ? (
              <Timeline
                project={id}
                session={session}
                files={mine}
                thread={thread.data}
                refresh={refresh}
                key={'log:' + scope}
              />
            ) : session ? (
              <div className="loading" />
            ) : (
              <Welcome
                agent={nextAgent}
                choose={(text) => {
                  update({ ...draft, text, retry: undefined, key: crypto.randomUUID() })
                  input.current?.focus()
                }}
              />
            )}
            <Composer
              key={'draft:' + scope}
              input={input}
              project={project}
              session={session}
              thread={thread.data}
              agents={health.data.agents}
              current={nextAgent}
              defaults={defaults}
              selection={selection}
              draft={draft}
              update={update}
              onSent={sent}
              disabled={project.status !== 'active' || !!error}
            />
          </>
        )}
        {project && artifacts && (
          <Artifacts
            project={id}
            current={mine}
            files={files}
            error={docs.error}
            close={() => setArtifacts(false)}
          />
        )}
      </main>
    </div>
  )
}
