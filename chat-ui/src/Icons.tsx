import { Avatar } from 'antd'
import { ClaudeFilled, OpenAIOutlined } from '@ant-design/icons'
import { Bot, ChartNoAxesColumn, CodeXml, Orbit, Zap } from 'lucide-react'

const brands = {
  codex: [OpenAIOutlined, '#18181b'],
  claude: [ClaudeFilled, '#cf6946'],
  qodercli: [CodeXml, '#5746bd'],
  codebuddy: [Zap, '#305ed4'],
  agy: [Orbit, '#7857bd'],
} as const

export function AgentIcon({ name, size = 32 }: { name?: string; size?: number }) {
  const [Icon, color] =
    name && Object.hasOwn(brands, name) ? brands[name as keyof typeof brands] : [Bot, 'var(--dim)']
  const compact = size <= 20
  const glyph = Math.round(size * (compact ? 1 : 0.63))
  return (
    <Avatar
      aria-hidden
      className={compact ? 'agent-icon compact' : 'agent-icon'}
      size={size}
      style={{ color, fontSize: glyph }}
      icon={<Icon size={glyph} />}
    />
  )
}

export function Brand() {
  return (
    <span className="brand" aria-hidden>
      <ChartNoAxesColumn size={17} strokeWidth={3.5} />
    </span>
  )
}
