import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Empty, Flex, Form, Input, Modal, Select, Skeleton, Tooltip } from 'antd'
import { Conversations } from '@ant-design/x'
import { ChevronsUpDown, FolderClosed, PanelLeftClose, Plus, Search, SquarePen } from 'lucide-react'
import { type Project, type Session, agentName, busy, post, timeOf, titleOf } from './api'
import { AgentIcon, Brand } from './Icons'
import './sidebar.css'

function NewProject({ select, first }: { select: (project: string) => void; first: boolean }) {
  const [open, setOpen] = useState(false)
  const client = useQueryClient()
  const create = useMutation({
    mutationFn: (input: { title: string; goal: string }) =>
      post<Project>('projects', {
        ...input,
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      }),
    onSuccess: async (project) => {
      await client.invalidateQueries({ queryKey: ['projects'] })
      select(project.project_id)
      setOpen(false)
    },
  })
  return (
    <>
      <Tooltip title="新建项目">
        <Button
          aria-label="新建项目"
          type={first ? 'default' : 'text'}
          block={first}
          icon={<Plus size={16} />}
          onClick={() => {
            create.reset()
            setOpen(true)
          }}
        >
          {first ? '新建项目' : null}
        </Button>
      </Tooltip>
      <Modal
        open={open}
        title="新建项目"
        onCancel={() => setOpen(false)}
        destroyOnHidden
        closable={!create.isPending}
        keyboard={!create.isPending}
        mask={{ closable: !create.isPending }}
        footer={null}
      >
        <Form layout="vertical" onFinish={(values) => create.mutate(values)}>
          <Form.Item
            name="title"
            label="项目名称"
            rules={[{ required: true, whitespace: true, message: '请输入项目名称' }]}
          >
            <Input autoFocus maxLength={120} />
          </Form.Item>
          <Form.Item
            name="goal"
            label="项目目标"
            rules={[{ required: true, whitespace: true, message: '请描述项目目标' }]}
          >
            <Input.TextArea rows={3} />
          </Form.Item>
          {create.error && <Alert type="error" title={create.error.message} />}
          <Flex justify="flex-end">
            <Button htmlType="submit" type="primary" loading={create.isPending}>
              创建并开始对话
            </Button>
          </Flex>
        </Form>
      </Modal>
    </>
  )
}

function timestamp(at: string) {
  const date = new Date(at)
  return date.toDateString() === new Date().toDateString()
    ? timeOf(at)
    : date.toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' })
}

const states: Record<string, string> = {
  running: '执行中',
  pending: '排队中',
  waiting_human: '待回答',
  failed: '运行异常',
}

export function Sidebar({
  projects,
  project,
  sessions,
  active,
  loading,
  choose,
  switchTo,
  close,
}: {
  projects: Project[]
  project?: Project
  sessions: Session[]
  active?: string
  loading: boolean
  choose: (id: string) => void
  switchTo: (id: string) => void
  close: () => void
}) {
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const agentFor = (s: Session) =>
    s.agent || (s.chat_agent === 'default' ? project?.profile_agent || project?.agent : s.chat_agent)
  const matches = query
    ? sessions.filter((s) =>
        [titleOf(s), agentName(agentFor(s)), s.thread_id].join(' ').toLowerCase().includes(query),
      )
    : sessions
  const projectHint = projects.length ? '请选择项目' : '请先新建项目'
  const sessionHint = query ? '无匹配会话' : '还没有会话'

  return (
    <aside className="sidebar" aria-label="项目与会话">
      <div className="side-head">
        <span className="wordmark">
          <Brand />
          Baton
        </span>
        <Tooltip title="收起侧栏">
          <Button aria-label="收起侧栏" type="text" icon={<PanelLeftClose size={17} />} onClick={close} />
        </Tooltip>
      </div>

      <div className="project-row">
        {!!projects.length && (
          <Select
            className="project-picker"
            aria-label="切换项目"
            variant="borderless"
            placeholder="选择项目"
            showSearch={{ optionFilterProp: ['label', 'value'] }}
            value={project?.project_id}
            onChange={choose}
            prefix={<FolderClosed size={16} />}
            suffixIcon={<ChevronsUpDown size={15} />}
            options={projects.map((p) => ({ value: p.project_id, label: p.title || p.project_id }))}
            optionRender={(o) => (
              <div className="project-option">
                <div>{o.label}</div>
                <small>{o.value}</small>
              </div>
            )}
          />
        )}
        <NewProject first={!projects.length} select={choose} />
      </div>
      <Input
        className="session-search"
        aria-label="搜索会话"
        placeholder="搜索会话"
        prefix={<Search size={15} />}
        disabled={!project}
        allowClear
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />

      <div className="session-title">
        <h2>
          会话 <span>{sessions.length}</span>
        </h2>
        <Button
          type="text"
          className="new-chat"
          aria-label="新建会话"
          icon={<SquarePen size={15} />}
          disabled={!project}
          onClick={() => switchTo('')}
        >
          新建
        </Button>
      </div>
      {loading ? (
        <Skeleton className="session-loading" active avatar={{ size: 32 }} paragraph={{ rows: 1 }} />
      ) : !project || !matches.length ? (
        <Empty
          className="session-empty"
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={<span role="status">{project ? sessionHint : projectHint}</span>}
        />
      ) : (
        <Conversations
          className="sessions"
          aria-label="会话列表"
          activeKey={active || ''}
          onActiveChange={switchTo}
          items={matches.map((s) => {
            const agent = agentFor(s)
            const title = titleOf(s) || s.thread_id
            return {
              key: s.thread_id,
              icon: <AgentIcon name={agent} size={32} />,
              label: (
                <span
                  className="session-item"
                  title={title}
                  role="button"
                  aria-current={active === s.thread_id}
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      e.stopPropagation()
                      switchTo(s.thread_id)
                    }
                  }}
                >
                  <span className="session-line">
                    <strong>{title}</strong>
                    <time dateTime={s.updated_at}>{timestamp(s.updated_at)}</time>
                  </span>
                  <span className="session-meta">
                    <span className="session-agent">{agentName(agent)}</span>
                    <span aria-hidden="true">·</span>
                    <span data-state={busy(s) ? 'busy' : s.state}>
                      {states[s.state] || s.turns + ' 轮'}
                    </span>
                  </span>
                </span>
              ),
            }
          })}
        />
      )}
    </aside>
  )
}
