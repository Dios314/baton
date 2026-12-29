import { useState } from 'react'
import { Alert, Button, Input, Modal, Tooltip } from 'antd'
import { useIsMutating, useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowUpToLine, Clock3, MessageSquarePlus, Paperclip, Pencil, Undo2 } from 'lucide-react'
import {
  chatQueue,
  editable,
  splitAttachments,
  threadKey,
  updateQueue,
  type Entry,
  type QueueAction,
  type Thread,
} from './api'

function content(event: Entry) {
  const { text, files } = splitAttachments(event.payload.text || '')
  const names = [...(event.images ?? []), ...files].map((file) => file.name)
  return { text, names }
}

type Dialog = { event: Entry; change: QueueAction }
const titles = {
  edit: '编辑排队消息',
  now: '停止当前回复并立即发送？',
  cancel: '撤回这条排队消息？',
}
const labels = { edit: '保存', now: '停止并立即发送', cancel: '确认撤回' }

export function Queue({
  project,
  id,
  thread,
  disabled,
  refresh,
}: {
  project: string
  id: string
  thread: Thread
  disabled: boolean
  refresh: () => Promise<unknown>
}) {
  const client = useQueryClient()
  const key = threadKey(project, id)
  const mutationKey = [...key, 'queue']
  const pending = useIsMutating({ mutationKey }) > 0
  const [dialog, setDialog] = useState<Dialog>()
  const update = useMutation({
    mutationKey,
    mutationFn: ({ event, change }: Dialog) =>
      updateQueue(project, id, client.getQueryData<Thread>(key), event, change),
    onSuccess: () => setDialog(undefined),
    // A conflict can mean the Agent just picked up this message.
    onSettled: refresh,
  })
  const run = thread.active_chat_run_id
  const rows = chatQueue(thread)
  const locked = disabled || pending
  function open(event: Entry, change: QueueAction) {
    update.reset()
    setDialog({ event, change })
  }
  const change = dialog?.change
  const original = dialog && content(dialog.event)
  const current = rows.find((e) => e.event_id === dialog?.event.event_id)
  const stale =
    !current ||
    !editable(current) ||
    current.payload.text !== dialog?.event.payload.text ||
    (change?.action === 'now' && change.run_id !== run)
  const unchanged =
    change?.action === 'edit' &&
    (change.text === original?.text || (!change.text.trim() && !original?.names.length))
  return (
    <>
      {!!rows.length && (
        <ol className="chat-queue" aria-label="排队消息">
          {rows.map((event) => {
            const { text, names } = content(event)
            const steering = !!run && event.steer_run_id === run
            const blocked = locked || !editable(event)
            return (
              <li key={event.event_id}>
                <span className={'queue-state' + (steering ? ' steering' : '')}>
                  {steering ? <MessageSquarePlus size={14} /> : <Clock3 size={14} />}
                  {steering ? '等待插话' : '排队中'}
                </span>
                <span className="queue-text" title={text}>
                  {text || names.join('、')}
                </span>
                {!!names.length && (
                  <span className="queue-count" title={names.join('、')} aria-label={names.join('、')}>
                    <Paperclip size={13} />
                    {names.length}
                  </span>
                )}
                <div className="queue-actions">
                  {run && (
                    <Tooltip title="停止当前回复并将本条消息置顶">
                      <Button
                        type="text"
                        size="small"
                        aria-label="立即发送（停止当前回复）"
                        disabled={blocked}
                        icon={<ArrowUpToLine size={14} />}
                        onClick={() => open(event, { action: 'now', run_id: run })}
                      >
                        立即发送
                      </Button>
                    </Tooltip>
                  )}
                  <Tooltip title="编辑">
                    <Button
                      type="text"
                      size="small"
                      aria-label="编辑"
                      disabled={blocked}
                      icon={<Pencil size={14} />}
                      onClick={() => open(event, { action: 'edit', text })}
                    />
                  </Tooltip>
                  <Tooltip title="撤回">
                    <Button
                      type="text"
                      size="small"
                      aria-label="撤回"
                      disabled={blocked}
                      icon={<Undo2 size={14} />}
                      onClick={() => open(event, { action: 'cancel' })}
                    />
                  </Tooltip>
                </div>
              </li>
            )
          })}
        </ol>
      )}
      {dialog && change && original && (
        <Modal
          open
          title={titles[change.action]}
          okText={labels[change.action]}
          okButtonProps={{ disabled: locked || stale || unchanged, danger: change.action !== 'edit' }}
          confirmLoading={pending}
          closable={!pending}
          keyboard={!pending}
          cancelButtonProps={{ disabled: pending }}
          onCancel={() => !pending && setDialog(undefined)}
          onOk={() => {
            if (!locked && !stale && !unchanged && !client.isMutating({ mutationKey }))
              update.mutate(dialog)
          }}
        >
          {change.action === 'now' && <p>这会停止当前回复，并把这条消息移到队首。</p>}
          {change.action === 'edit' ? (
            <Input.TextArea
              aria-label="排队消息内容"
              autoFocus
              autoSize={{ minRows: 3, maxRows: 8 }}
              value={change.text}
              readOnly={pending}
              onChange={(e) =>
                setDialog({ ...dialog, change: { action: 'edit', text: e.target.value } })
              }
            />
          ) : (
            <div className="queue-preview">{original.text}</div>
          )}
          {!!original.names.length && (
            <p className="queue-files">
              <Paperclip size={14} /> {change.action === 'edit' && '保留附件 · '}
              {original.names.join('、')}
            </p>
          )}
          {stale ? (
            <Alert type="warning" showIcon title="消息或当前回复已变化，请关闭后重新核对" />
          ) : (
            update.error && <Alert type="error" showIcon title={'操作失败 · ' + update.error.message} />
          )}
        </Modal>
      )}
    </>
  )
}
