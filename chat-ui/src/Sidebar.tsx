import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Empty, Flex, Form, Input, Modal, Select, Skeleton, Tooltip } from 'antd'
import { Conversations } from '@ant-design/x'
import { ChevronsUpDown, FolderClosed, PanelLeftClose, Plus, Search, SquarePen } from 'lucide-react'
import { type Project, type Session, agentName, post, timeOf, titleOf } from './api'
import { AgentIcon, Brand } from './Icons'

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
          type={first ? 'primary' : 'text'}
          icon={<Plus size={17} />}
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
          <Button htmlType="submit" type="primary" block loading={create.isPending}>
            创建并开始对话
          </Button>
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
  const matches = sessions.filter((s) =>
    [titleOf(s), agentName(s.agent), s.thread_id]
      .join(' ')
      .toLowerCase()
      .includes(search.toLowerCase().trim()),
  )
  return (
    <aside className="sidebar">
      <div className="side-head">
        <Flex gap={10} align="center" className="wordmark">
          <Brand />
          Baton
        </Flex>
        <Button aria-label="收起侧栏" type="text" icon={<PanelLeftClose size={18} />} onClick={close} />
      </div>
      <Flex align="center" className="project-label" justify="space-between">
        <span>项目</span>
        <NewProject first={!projects.length} select={choose} />
      </Flex>
      {!!projects.length && (
        <Select
          className="project-picker"
          aria-label="切换项目"
          placeholder="选择项目"
          showSearch={{ optionFilterProp: ['label', 'value'] }}
          value={project?.project_id}
          onChange={choose}
          prefix={<FolderClosed size={17} />}
          suffixIcon={<ChevronsUpDown size={16} />}
          options={projects.map((p) => ({ value: p.project_id, label: p.title || p.project_id }))}
          optionRender={(o) => (
            <div className="project-option">
              <div>{o.label}</div>
              <small>{o.value}</small>
            </div>
          )}
        />
      )}
      {project && (
        <>
          <Button
            type="primary"
            className="new-chat"
            icon={<SquarePen size={16} />}
            onClick={() => switchTo('')}
          >
            新建会话
          </Button>
          <div className="session-title">
            会话 <span>{sessions.length}</span>
          </div>
          <Input
            allowClear
            variant="filled"
            prefix={<Search size={15} />}
            placeholder="搜索会话"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {loading ? (
            <Skeleton active />
          ) : !matches.length ? (
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={search ? '无匹配会话' : '还没有会话'}
            />
          ) : (
            <Conversations
              className="sessions"
              aria-label="会话列表"
              activeKey={active || ''}
              onActiveChange={switchTo}
              items={matches.map((s) => {
                const agent =
                  s.agent ||
                  (s.chat_agent === 'default' ? project.profile_agent || project.agent : s.chat_agent)
                return {
                  key: s.thread_id,
                  icon: <AgentIcon name={agent} size={33} />,
                  label: (
                    <span
                      className="session-item"
                      title={titleOf(s)}
                      role="button"
                      tabIndex={0}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          switchTo(s.thread_id)
                        }
                      }}
                    >
                      <span className="session-line">
                        <strong>{titleOf(s)}</strong>
                        <time>{timestamp(s.updated_at)}</time>
                      </span>
                      <span className="session-meta">
                        {agentName(agent)} <span>·</span> {states[s.state] || s.turns + ' 轮'}
                      </span>
                    </span>
                  ),
                }
              })}
            />
          )}
        </>
      )}
    </aside>
  )
}
