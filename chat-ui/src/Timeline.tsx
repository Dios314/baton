import { useLayoutEffect, useRef } from 'react'
import { Alert, Button, Flex, Image, Spin } from 'antd'
import { Bubble } from '@ant-design/x'
import { ArrowUpRight, ClipboardList, FileSearch, ListChecks } from 'lucide-react'
import {
  type Artifact,
  type Session,
  type Thread,
  agentName,
  busy,
  projectPath,
  splitAttachments,
  timeline,
  timeOf,
} from './api'
import { AgentIcon } from './Icons'
import { ArtifactCard, CopyButton, Markdown, Uploaded } from './Files'
import { QuestionCard } from './Question'

const starters = [
  {
    icon: ClipboardList,
    label: '总结项目进展和阻塞项',
    prompt: '请总结项目当前的进展、阻塞项和下一步。',
  },
  {
    icon: ListChecks,
    label: '按目标拆分开发任务',
    prompt: '请根据项目目标拆分任务，列出依赖和验收条件。',
  },
  { icon: FileSearch, label: '检查最新产物', prompt: '请检查最新的项目产物，列出需要我确认的问题。' },
]
export function Welcome({ agent, choose }: { agent?: string; choose: (message: string) => void }) {
  return (
    <div className="welcome">
      <AgentIcon name={agent} size={52} />
      <h1>与 {agentName(agent)} 对话</h1>
      <Flex vertical gap={8} className="starters">
        {starters.map(({ icon: Icon, label, prompt }) => (
          <Button key={label} icon={<Icon size={16} />} onClick={() => choose(prompt)}>
            {label}
            <ArrowUpRight size={14} />
          </Button>
        ))}
      </Flex>
    </div>
  )
}
function day(date: Date) {
  if (date.toDateString() === new Date().toDateString()) return '今天'
  return date.toLocaleDateString('zh-CN', { month: 'long', day: 'numeric', year: 'numeric' })
}
function UserMessage({
  event,
  project,
}: {
  event: NonNullable<Thread['events']>[number]
  project: string
}) {
  const { text, files } = splitAttachments(event.payload.text || '')
  return (
    <Bubble
      placement="end"
      className="user-message"
      content={
        <div className="user-content" title={timeOf(event.occurred_at)}>
          {!!event.images?.length && (
            <div className="user-images">
              <Image.PreviewGroup>
                {event.images.map((image, i) => (
                  <Image
                    key={image.id + i}
                    alt={image.name}
                    width={150}
                    height={108}
                    style={{ objectFit: 'contain' }}
                    src={'/api/' + projectPath(project) + 'images/' + encodeURIComponent(image.id)}
                  />
                ))}
              </Image.PreviewGroup>
            </div>
          )}
          {files.map((file, i) => (
            <Uploaded key={file.id + i} file={file} project={project} />
          ))}
          {text && <div className="user-text">{text}</div>}
          {event.state === 'consumed' &&
            event.steer_run_id &&
            event.steer_run_id === event.last_run_id && <small className="delivered">插话已送达</small>}
        </div>
      }
    />
  )
}

export function Timeline({
  project,
  session,
  thread,
  files,
  refresh,
}: {
  project: string
  session: Session
  thread: Thread
  files: Artifact[]
  refresh: () => void
}) {
  const scroll = useRef<HTMLDivElement>(null)
  const follow = useRef(true)
  const previousTop = useRef(0)
  const rows = timeline(thread)
  const running = thread.active_chat_run_id || busy(session)
  useLayoutEffect(() => {
    const scrollToEnd = () => {
      const el = scroll.current
      if (el && follow.current) {
        el.scrollTop = el.scrollHeight
        previousTop.current = el.scrollTop
      }
    }
    scrollToEnd()
    const observer = new ResizeObserver(scrollToEnd)
    const el = scroll.current!
    observer.observe(el)
    observer.observe(el.firstElementChild!)
    return () => observer.disconnect()
  }, [])
  const limited = (thread.events?.length ?? 0) >= 30 || (thread.messages?.length ?? 0) >= 30
  return (
    <div
      className="transcript"
      ref={scroll}
      onScroll={(e) => {
        const el = e.currentTarget
        // New file cards can increase the height between a scroll event and the
        // resize callback. Only scrolling up should turn off automatic following.
        if (el.scrollHeight - el.scrollTop - el.clientHeight < 72) follow.current = true
        else if (el.scrollTop < previousTop.current) follow.current = false
        previousTop.current = el.scrollTop
      }}
    >
      <div role="log" aria-label="对话消息" className="timeline">
        {limited && <small className="history-note">当前显示最近 30 条事件和 30 条通知</small>}
        {rows.map((row, index) => {
          const date = day(new Date(row.at))
          const separate = index === 0 || day(new Date(rows[index - 1].at)) !== date
          return (
            <div key={row.key}>
              {separate && (
                <div className="date-line">
                  <span>{date}</span>
                </div>
              )}
              {row.type === 'user' ? (
                <UserMessage event={row.event} project={project} />
              ) : row.type === 'question' ? (
                <QuestionCard question={row.question} project={project} refresh={refresh} />
              ) : (
                <Bubble
                  variant="borderless"
                  className="reply"
                  footer={
                    <Flex align="center" gap={6} className="reply-meta">
                      <AgentIcon name={row.message.agent || session.agent} size={14} />
                      <strong>{agentName(row.message.agent || session.agent)}</strong>
                      <span aria-hidden>·</span>
                      <time dateTime={row.at}>{timeOf(row.at)}</time>
                      <CopyButton text={row.message.text} />
                    </Flex>
                  }
                  content={
                    <>
                      <Markdown text={row.message.text} />
                      {row.run &&
                        files
                          .filter((f) => f.source === row.run)
                          .map((file) => (
                            <ArtifactCard key={file.path + file.sha256} project={project} file={file} />
                          ))}
                    </>
                  }
                />
              )}
            </div>
          )
        })}
        {running && (
          <Flex gap={12} align="center" className="working">
            <Spin size="small" />
            {!thread.active_chat_run_id && session.state === 'pending'
              ? '消息已排队'
              : 'Agent 正在处理…'}
          </Flex>
        )}
        {!thread.active_chat_run_id && session.state === 'failed' && (
          <Alert
            showIcon
            type="error"
            title="本轮运行异常"
            description={thread.events?.find((e) => e.error)?.error || '请检查项目的执行器或稍后重试。'}
          />
        )}
      </div>
    </div>
  )
}
