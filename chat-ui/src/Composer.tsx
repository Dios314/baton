import { type RefObject, useState, useEffect } from 'react'
import { Alert, App, Button, Flex, Image, Segmented, Select, Tooltip, Upload } from 'antd'
import { Sender } from '@ant-design/x'
import type { SenderRef } from '@ant-design/x/es/sender'
import { ArrowUp, Paperclip, X, ChevronDown } from 'lucide-react'
import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  api,
  ChatSendError,
  draftExecution,
  type Execution,
  type Catalog,
  agentName,
  isPicture,
  steerRestriction,
  submit,
  threadKey,
  type Draft,
  type Agent,
  type Project,
  type Session,
  type Thread,
} from './api'
import { ChatFile } from './Files'
import { AgentIcon } from './Icons'
import { Queue } from './Queue'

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
  defaults,
  selection,
  session,
  thread,
  draft,
  update,
  onSent,
  input,
  disabled,
}: {
  project: Project
  agents: Agent[]
  current?: string
  defaults?: Execution
  selection: string
  session?: Session
  thread?: Thread
  draft: Draft
  update: (draft: Draft) => void
  onSent: (draft: Draft) => void
  input: RefObject<SenderRef | null>
  disabled: boolean
}) {
  const { message } = App.useApp()
  const query = useQueryClient()
  const [drag, setDrag] = useState(false)
  const id = project.project_id
  const runId = thread?.active_chat_run_id
  const restriction = session && steerRestriction(session, draft)
  const mode = draft.retry
    ? draft.retry.steer_run_id
      ? 'steer'
      : 'later'
    : restriction
      ? 'later'
      : (draft.mode ?? 'steer')
  const refresh = () =>
    Promise.all([
      query.invalidateQueries({ queryKey: threadKey(id, draft.thread) }),
      query.invalidateQueries({ queryKey: ['chat', id, 'sessions'] }),
      query.invalidateQueries({ queryKey: ['chat', id, 'files'] }),
    ])
  const mutationKey = ['send', id, draft.thread]
  const sending = useIsMutating({ mutationKey }) > 0
  const mutation = useMutation({
    mutationKey,
    mutationFn: (request: { data: Draft; session?: Session; runId?: string }) =>
      submit(id, request.session, request.data, request.runId),
    onSuccess: async (_, { data: sent }) => {
      await refresh()
      onSent(sent)
    },
    onError: (error, { data: sent }) => {
      if (error instanceof ChatSendError) {
        update({ ...sent, retry: error.input })
        void refresh()
      }
    },
  })
  const blocked = disabled || sending
  const edit = (patch: Partial<Draft>) => {
    if (query.isMutating({ mutationKey })) return
    if (mutation.error) mutation.reset()
    update({ ...draft, ...patch, retry: undefined, key: crypto.randomUUID() })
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
    if (!ready || query.isMutating({ mutationKey })) return
    mutation.mutate({ data: draft, session, runId })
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
      {session && thread && (
        <Queue
          project={id}
          id={session.thread_id}
          thread={thread}
          disabled={disabled}
          refresh={refresh}
        />
      )}
      {!sending && (mutation.error || draft.retry) && (
        <Alert
          type="error"
          showIcon
          title={'发送失败，草稿已保留' + (mutation.error ? ' · ' + mutation.error.message : '')}
          description={draft.retry && '直接重试将沿用原请求。修改草稿后会作为新消息发送。'}
        />
      )}
      {project.status !== 'active' && (
        <Alert type="warning" title="项目已暂停或冻结，暂时无法发送消息" />
      )}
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
          <>
            {runId && (
              <div className="delivery">
                <Segmented<'steer' | 'later'>
                  aria-label="发送方式"
                  size="small"
                  value={mode}
                  disabled={blocked}
                  options={[
                    { label: '插话', value: 'steer', disabled: !!restriction },
                    { label: '之后发送', value: 'later' },
                  ]}
                  onChange={(mode) => edit({ mode })}
                />
                <span role="status">
                  {draft.retry
                    ? '重试将沿用原发送方式和目标'
                    : restriction ||
                      (mode === 'steer'
                        ? '当前 Agent 会在安全点读取，来不及则自动排队'
                        : '当前回复结束后，按队列顺序发送')}
                </span>
              </div>
            )}
            {!!draft.files.length && (
              <div className="pending-files">
                {draft.files.map((file, i) => (
                  <Pending
                    key={file.name + i}
                    file={file}
                    remove={() => edit({ files: draft.files.filter((_, j) => j !== i) })}
                  />
                ))}
              </div>
            )}
          </>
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
                onChange={(agent) => edit({ agent, execution: {} })}
              />
              <ExecutionPickers
                key={current}
                provider={current}
                defaults={defaults}
                value={draftExecution(session, draft) ?? {}}
                change={(execution) => edit({ execution })}
                disabled={blocked}
              />
            </Flex>
            <Flex align="center" gap={12}>
              <span className="hint">{drag ? '松开添加附件' : 'Shift + Enter 换行'}</span>
              <SendButton
                className="submit"
                aria-label="发送"
                disabled={!ready}
                loading={sending}
                icon={<ArrowUp size={17} strokeWidth={2.3} />}
              />
            </Flex>
          </Flex>
        )}
      />
    </section>
  )
}

function ExecutionPickers({
  provider,
  defaults,
  value,
  change,
  disabled,
}: {
  provider?: string
  defaults?: Execution
  value: Execution
  change: (x: Execution) => void
  disabled: boolean
}) {
  const [open, setOpen] = useState(false)
  const query = useQuery({
    queryKey: ['models', provider],
    queryFn: async () =>
      (await api<Catalog[]>('agents/models?provider=' + encodeURIComponent(provider!))).find(
        (a) => a.name === provider,
      ) ?? null,
    enabled: open && !!provider,
    staleTime: 15000,
    retry: false,
    refetchOnWindowFocus: false,
  })
  const data = query.data
  const models = data?.models ?? []
  const modelID = value.model || defaults?.model || data?.model || models.find((m) => m.default)?.id
  const selected = models.find((m) => m.id === modelID)
  const efforts = selected?.efforts ?? data?.efforts ?? []
  const inheritedEffort = !value.model || value.model === defaults?.model ? defaults?.effort : undefined
  const common = {
    variant: 'borderless' as const,
    disabled: disabled || !provider,
    onOpenChange: setOpen,
    loading: query.isFetching,
    suffixIcon: <ChevronDown size={13} />,
  }
  const hint = query.isFetching
    ? '正在读取…'
    : query.isError || !data
      ? '读取失败，重新打开重试'
      : undefined
  return (
    <>
      <Select
        {...common}
        aria-label="选择模型"
        className="model-picker"
        popupMatchSelectWidth={260}
        showSearch={{ optionFilterProp: ['label', 'value'] }}
        value={value.model || ''}
        options={[
          { value: '', label: defaults?.model ? '默认 · ' + defaults.model : '默认模型' },
          ...models.map((m) => ({ value: m.id, label: m.label || m.id })),
          ...(!models.length ? [{ value: '-', label: hint || '暂无可选模型', disabled: true }] : []),
        ]}
        onChange={(model) => change({ profile: value.profile, model: model || undefined })}
      />
      <Select
        {...common}
        aria-label="选择思考强度"
        className="effort-picker"
        popupMatchSelectWidth={200}
        value={value.effort || ''}
        options={[
          { value: '', label: inheritedEffort ? '默认思考 · ' + inheritedEffort : '默认思考强度' },
          ...efforts.map((e) => ({ value: e, label: '思考 · ' + e })),
          ...(!efforts.length ? [{ value: '-', label: hint || '暂无可选强度', disabled: true }] : []),
        ]}
        onChange={(effort) => change({ ...value, effort: effort || undefined })}
      />
    </>
  )
}
