import { type RefObject, useState, useRef, useEffect } from 'react'
import { Alert, App, Button, Flex, Image, Select, Tooltip, Upload } from 'antd'
import { Sender } from '@ant-design/x'
import type { SenderRef } from '@ant-design/x/es/sender'
import { ArrowUp, Paperclip, X, ChevronDown } from 'lucide-react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { agentName, isPicture, submit, type Draft, type Agent, type Project, type Session } from './api'
import { ChatFile } from './Files'
import { AgentIcon } from './Icons'

export function fresh(thread?: string): Draft {
  return {
    text: '',
    files: [],
    key: crypto.randomUUID(),
    thread: thread || 'chat-' + crypto.randomUUID(),
  }
}

function Pending({ file, remove }: { file: File; remove: () => void }) {
  const [url, setURL] = useState<string>()
  useEffect(() => {
    if (!isPicture(file)) return
    const image = URL.createObjectURL(file)
    setURL(image)
    return () => URL.revokeObjectURL(image)
  }, [file])
  return (
    <div className="pending-file">
      {url ? (
        <Image width={52} height={52} src={url} alt={file.name} style={{ objectFit: 'cover' }} />
      ) : (
        <ChatFile name={file.name} bytes={file.size} />
      )}
      <Button
        shape="circle"
        size="small"
        icon={<X size={13} />}
        aria-label={'移除 ' + file.name}
        onClick={remove}
      />
    </div>
  )
}

export function Composer({
  project,
  agents,
  current,
  selection,
  session,
  draft,
  update,
  onSent,
  input,
  disabled,
}: {
  project: Project
  agents: Agent[]
  current?: string
  selection: string
  session?: Session
  draft: Draft
  update: (draft: Draft) => void
  onSent: (draft: Draft) => void
  input: RefObject<SenderRef | null>
  disabled: boolean
}) {
  const { message } = App.useApp()
  const query = useQueryClient()
  const [drag, setDrag] = useState(false)
  const pending = useRef(false)
  const mutation = useMutation({
    mutationFn: (data: Draft) => submit(project.project_id, session, data),
    onSuccess: async (_, sent) => {
      await query.invalidateQueries({ queryKey: ['chat', project.project_id] })
      onSent(sent)
    },
    onSettled: () => {
      pending.current = false
    },
  })
  const blocked = disabled || mutation.isPending
  const edit = (patch: Partial<Draft>) => {
    if (pending.current) return
    if (mutation.error) mutation.reset()
    update({ ...draft, ...patch, key: crypto.randomUUID() })
  }
  function attach(list: File[]) {
    if (blocked) return
    const files = [...draft.files, ...list]
    if (files.length > 8 || files.filter(isPicture).length > 4)
      return void message.warning('每条消息最多 8 个附件，其中最多 4 张图片')
    if (list.some((f) => !f.size || f.size > 8 * 1024 * 1024))
      return void message.warning('请选择非空文件，每个附件不超过 8 MiB')
    edit({ files })
  }
  const ready = !blocked && Boolean(draft.text.trim() || draft.files.length)
  const send = () => {
    if (!ready || pending.current) return
    pending.current = true
    mutation.mutate(draft)
  }
  const options = [
    { value: 'default', label: '跟随项目 · ' + agentName(project.profile_agent || project.agent) },
    ...agents.map((a) => ({
      value: a.name,
      disabled: !a.available,
      label: agentName(a.name) + (a.available ? '' : ' · 不可用'),
    })),
  ]
  return (
    <section
      className={'compose' + (drag ? ' dragging' : '')}
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes('Files')) {
          e.preventDefault()
          setDrag(true)
        }
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node)) setDrag(false)
      }}
      onDrop={(e) => {
        e.preventDefault()
        setDrag(false)
        attach(Array.from(e.dataTransfer.files))
      }}
    >
      {mutation.error && (
        <Alert type="error" showIcon title={'发送失败，草稿已保留 · ' + mutation.error.message} />
      )}
      {project.status !== 'active' && <Alert type="warning" title="项目已暂停或冻结，暂时无法发送消息" />}
      <Sender
        ref={input}
        className="editor"
        suffix={false}
        placeholder={drag ? '松开添加附件' : `发消息给 ${agentName(current)}…`}
        value={draft.text}
        readOnly={blocked}
        onChange={(text) => edit({ text })}
        onPasteFile={(files) => attach(Array.from(files))}
        onSubmit={send}
        autoSize={{ minRows: 1, maxRows: 7 }}
        header={
          !!draft.files.length && (
            <div className="pending-files">
              {draft.files.map((file, i) => (
                <Pending
                  key={file.name + i}
                  file={file}
                  remove={() => edit({ files: draft.files.filter((_, j) => j !== i) })}
                />
              ))}
            </div>
          )
        }
        footer={(_, { components: { SendButton } }) => (
          <Flex justify="space-between" align="center">
            <Flex align="center" gap={4} className="tools">
              <Upload
                showUploadList={false}
                multiple
                disabled={blocked}
                beforeUpload={(file, list) => {
                  if (file === list[0]) attach(list)
                  return Upload.LIST_IGNORE
                }}
              >
                <Tooltip title="添加图片或文件，每个最多 8 MiB">
                  <Button
                    type="text"
                    disabled={blocked}
                    aria-label="添加附件"
                    icon={<Paperclip size={17} />}
                  />
                </Tooltip>
              </Upload>
              <span className="divider" />
              <Select
                aria-label="选择 Agent"
                variant="borderless"
                disabled={blocked}
                value={selection}
                options={options}
                labelRender={() => (
                  <Flex gap={7} align="center">
                    <AgentIcon name={current} size={16} />
                    <span>{agentName(current)}</span>
                  </Flex>
                )}
                className="agent-picker"
                suffixIcon={<ChevronDown size={13} />}
                popupMatchSelectWidth={230}
                onChange={(agent) => edit({ agent })}
              />
            </Flex>
            <Flex align="center" gap={12}>
              <span className="hint">{drag ? '松开添加附件' : 'Shift + Enter 换行'}</span>
              <SendButton
                className="submit"
                aria-label="发送"
                disabled={!ready}
                loading={mutation.isPending}
                icon={<ArrowUp size={17} strokeWidth={2.3} />}
              />
            </Flex>
          </Flex>
        )}
      />
    </section>
  )
}
