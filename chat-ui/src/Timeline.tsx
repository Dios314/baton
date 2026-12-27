import { useLayoutEffect, useRef } from 'react'
import { Alert, Button, Flex, Image, Spin } from 'antd'
import { Bubble } from '@ant-design/x'
import { ClipboardList, FileSearch, ListChecks } from 'lucide-react'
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
import { AgentIcon, Brand } from './Icons'
import { ArtifactCard, CopyButton, Markdown, Uploaded } from './Files'
import { QuestionCard } from './Question'

export function Welcome({ choose }: { choose: (message: string) => void }) {
  return (
    <div className="welcome">
      <Brand large />
      <h1>从哪里开始？</h1>
      <p>让 Agent 查看项目、安排任务，或直接发来文件。</p>
      <Flex gap={10} wrap justify="center">
        <Button
          icon={<ClipboardList size={16} />}
          onClick={() => choose('请总结项目当前的进展、阻塞项和下一步。')}
        >
          了解进展
        </Button>
        <Button
          icon={<ListChecks size={16} />}
          onClick={() => choose('请根据项目目标拆分任务，列出依赖和验收条件。')}
        >
          拆分任务
        </Button>
        <Button
          icon={<FileSearch size={16} />}
          onClick={() => choose('请检查最新的项目产物，列出需要我确认的问题。')}
        >
          检查产物
        </Button>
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
      header={<time>{timeOf(event.occurred_at)}</time>}
      content={
        <div className="user-content">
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
  const running = busy(session)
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
                  avatar={<AgentIcon name={row.message.agent || session.agent} size={34} />}
                  header={
                    <Flex align="center" gap={10}>
                      <strong>{agentName(row.message.agent || session.agent)}</strong>
                      <time>{timeOf(row.at)}</time>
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
            {session.state === 'pending' ? '消息已排队' : 'Agent 正在处理…'}
          </Flex>
        )}
        {session.state === 'failed' && (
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
