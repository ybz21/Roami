import { MegaphoneIcon, SwarmIcon, TargetIcon } from '../../icons'
import type { SwarmLogo } from './swarm-protocol'
import './swarm-mark.css'

const icons = { swarm: SwarmIcon, broadcast: MegaphoneIcon, target: TargetIcon }

export default function SwarmMark({ name, logo, compact = false }: { name: string; logo?: SwarmLogo; compact?: boolean }) {
  const Icon = logo && logo !== 'initial' ? icons[logo] : undefined
  const initial = Array.from(name).find(character => /[\p{L}\p{N}]/u.test(character))
  const iconSize = compact ? 13 : 17
  return <span className="swarm-mark" data-compact={compact} aria-hidden="true">
    {Icon ? <Icon size={iconSize} /> : initial ? initial.toLocaleUpperCase() : <SwarmIcon size={iconSize} />}
  </span>
}
