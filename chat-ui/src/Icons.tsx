import { Avatar } from 'antd'
import { Asterisk, Bot, ChartNoAxesColumn, CodeXml, Orbit, Terminal, Zap } from 'lucide-react'
const brands = {
  codex: [Terminal, '#343a4b', '#ebedf2'],
  claude: [Asterisk, '#bb573e', '#feeee6'],
  qodercli: [CodeXml, '#157c68', '#e3f5eb'],
  codebuddy: [Zap, '#455fca', '#e7edff'],
  agy: [Orbit, '#8160c2', '#f0eaff'],
} as const
export function AgentIcon({ name, size = 32 }: { name?: string; size?: number }) {
  const [Icon, color, background] =
    name && Object.hasOwn(brands, name)
      ? brands[name as keyof typeof brands]
      : [Bot, '#077e6c', '#dff5ed']
  return (
    <Avatar
      size={size}
      shape="square"
      style={{ background, color, borderRadius: size * 0.3, flexShrink: 0 }}
      icon={<Icon size={Math.round(size * 0.6)} strokeWidth={2.2} />}
    />
  )
}
export function Brand({ large = false }: { large?: boolean }) {
  return (
    <span className={'brand' + (large ? ' large' : '')}>
      <ChartNoAxesColumn size={large ? 33 : 23} strokeWidth={3.5} />
    </span>
  )
}
