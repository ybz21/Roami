import { SwarmIcon } from '../../icons'
import './swarm-mark.css'

export default function SwarmMark({ name, compact = false }: { name: string; compact?: boolean }) {
  const initial = Array.from(name).find(character => /[\p{L}\p{N}]/u.test(character))
  return <span className="swarm-mark" data-compact={compact} aria-hidden="true">
    {initial ? initial.toLocaleUpperCase() : <SwarmIcon size={15} />}
  </span>
}
