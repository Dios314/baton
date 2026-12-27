import { memo, useState } from 'react'
import {
  App,
  Button,
  Drawer,
  Empty,
  Flex,
  Modal,
  Result,
  Segmented,
  Skeleton,
  Tooltip,
  Typography,
} from 'antd'
import { FileCard } from '@ant-design/x'
import { useQuery } from '@tanstack/react-query'
import { Copy, Link2, Download, FileCode2, FileText, FileSpreadsheet } from 'lucide-react'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import { api, fileURL, projectPath, type Attachment, type Artifact } from './api'

export const Markdown = memo(function Markdown({ text }: { text: string }) {
  const html = marked.parse(text, { async: false, breaks: true, gfm: true })
  const safe = DOMPurify.sanitize(html, {
    ALLOWED_TAGS: [
      'p',
      'div',
      'span',
      'em',
      'strong',
      'a',
      'ul',
      'ol',
      'li',
      'del',
      'hr',
      'br',
      'pre',
      'code',
      'blockquote',
      'table',
      'thead',
      'tbody',
      'tr',
      'th',
      'td',
      'h1',
      'h2',
      'h3',
      'h4',
      'h5',
      'h6',
      'kbd',
      'sup',
      'sub',
      'details',
      'summary',
    ],
    ALLOWED_ATTR: ['href', 'title'],
    ALLOW_DATA_ATTR: false,
    ALLOWED_URI_REGEXP: /^(https?:|mailto:)/i,
  })
  return (
    <div
      className="md"
      dangerouslySetInnerHTML={{ __html: safe }}
      onClick={(e) => {
        const link = (e.target as Element).closest('a')
        if (link?.href) {
          e.preventDefault()
          window.open(link.href, '_blank', 'noopener,noreferrer')
        }
      }}
    />
  )
})

export function CopyButton({
  text,
  label = '复制消息',
  link,
}: {
  text: string
  label?: string
  link?: boolean
}) {
  const { message } = App.useApp()
  return (
    <Tooltip title={label}>
      <Button
        type="text"
        aria-label={label}
        size="small"
        icon={link ? <Link2 size={16} /> : <Copy size={14} />}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(text)
            message.success('已复制')
          } catch {
            message.error('无法访问剪贴板，请手动复制')
          }
        }}
      />
    </Tooltip>
  )
}

function icon(name: string) {
  if (/\.(csv|tsv|xlsx?)$/i.test(name)) return <FileSpreadsheet size={18} />
  if (/\.(txt|md|pdf|docx?)$/i.test(name)) return <FileText size={18} />
  return <FileCode2 size={18} />
}
// Override FileCard's extension palette for pending, received and generated files alike.
export function ChatFile({ name, bytes }: { name: string; bytes: number }) {
  return (
    <FileCard
      name={name}
      byte={bytes}
      type="file"
      icon={icon(name)}
      styles={{ icon: { color: 'var(--dim)' } }}
    />
  )
}

export function Uploaded({ file, project }: { file: Attachment; project: string }) {
  return (
    <a
      className="uploaded"
      download={file.name}
      href={fileURL(project, file)}
      aria-label={'下载 ' + file.name}
    >
      <ChatFile name={file.name} bytes={file.bytes} />
      <Download size={16} />
    </a>
  )
}
const filename = (f: Artifact) => f.path.slice('artifacts/'.length)
const fileKey = (project: string, f: Artifact) => ({
  queryKey: ['artifact', project, f.path, f.sha256],
  queryFn: async () => {
    const { file, content } = await api<{ file: Artifact; content: string }>(
      projectPath(project) + 'file?path=' + encodeURIComponent(f.path),
    )
    if (file.sha256 !== f.sha256) throw Error('该文件已有新版本，请刷新产物列表')
    return content
  },
})
function save(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'application/octet-stream' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
}

export function ArtifactCard({ project, file }: { project: string; file: Artifact }) {
  const { message } = App.useApp()
  const [open, setOpen] = useState(false)
  const [source, setSource] = useState(false)
  const query = useQuery({ ...fileKey(project, file), enabled: open, staleTime: Infinity, retry: false })
  const name = filename(file)
  async function download() {
    const { data, error } = query.data === undefined ? await query.refetch() : query
    if (data !== undefined) save(name, data)
    else message.error(error?.message || '下载失败')
  }
  return (
    <>
      <div className="artifact-card">
        <button
          className="file-open"
          aria-label={'预览 ' + name}
          type="button"
          onClick={() => setOpen(true)}
        >
          <ChatFile name={name} bytes={file.bytes} />
        </button>
        <Tooltip title="下载">
          <Button
            type="text"
            size="small"
            loading={query.isFetching && !open}
            aria-label={'下载 ' + name}
            icon={<Download size={17} />}
            onClick={download}
          />
        </Tooltip>
      </div>
      <Modal
        open={open}
        width={800}
        onCancel={() => setOpen(false)}
        title={<Typography.Text ellipsis>{name}</Typography.Text>}
        footer={
          <Flex align="center" gap={12} justify="end">
            {/\.md$/i.test(name) && (
              <Button type="text" onClick={() => setSource(!source)}>
                {source ? '预览' : '源码'}
              </Button>
            )}
            {query.data !== undefined && <CopyButton text={query.data} label="复制内容" />}
            <Button type="primary" icon={<Download size={16} />} onClick={download}>
              下载
            </Button>
          </Flex>
        }
      >
        <div className="file-preview">
          {query.isPending ? (
            <Skeleton active />
          ) : query.error ? (
            <Result status="warning" subTitle={query.error.message} />
          ) : !source && /\.md$/i.test(name) && query.data.length < 200000 ? (
            <Markdown text={query.data} />
          ) : (
            <pre>{query.data}</pre>
          )}
        </div>
      </Modal>
    </>
  )
}
export function Artifacts({
  project,
  current,
  files,
  close,
  error,
}: {
  project: string
  current: Artifact[]
  files: Artifact[]
  close: () => void
  error?: Error | null
}) {
  const [scope, setScope] = useState(current.length ? 'thread' : 'all')
  const shown = scope === 'thread' ? current : files
  return (
    <Drawer title="产物" open onClose={close} size={398} styles={{ body: { padding: 18 } }}>
      <Segmented
        block
        value={scope}
        onChange={setScope}
        options={[
          { value: 'thread', label: '本次会话 · ' + current.length },
          { value: 'all', label: '项目全部 · ' + files.length },
        ]}
      />
      <div className="file-list">
        {error ? (
          <Result status="warning" subTitle={error.message} />
        ) : !shown.length ? (
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无产物" />
        ) : (
          shown.map((f) => <ArtifactCard key={f.path + f.sha256} file={f} project={project} />)
        )}
      </div>
    </Drawer>
  )
}
