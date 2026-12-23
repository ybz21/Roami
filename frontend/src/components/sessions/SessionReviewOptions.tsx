import { useId, useState } from 'react'
import type { AgentDefinition } from '../../agent-registry'
import { agentLaunch } from '../../agent-command'
import type { Preferences } from '../../preferences'
import { AgentLogo, ChevronDown } from '../../icons'
import { useI18n } from '../../i18n'
import type { ReviewIntent } from './session-lifecycle'
import './session-review.css'

export function useReviewDraft(author: string, agents: AgentDefinition[], eligible: boolean) {
  const [enabled, setEnabled] = useState(false)
  const [choice, setChoice] = useState('')
  const reviewers = agents
  const suggested = reviewers.find(item => item.kind === (author === 'codex' ? 'claude' : 'codex'))
    || reviewers.find(item => item.kind !== author) || reviewers[0]
  const selected = reviewers.find(item => item.kind === choice) || suggested
  const available = eligible && author !== 'none' && !!selected
  const open = available && enabled
  return {
    agents: reviewers, available, open, selected, setChoice,
    toggle: () => setEnabled(value => !value),
    reset: () => { setEnabled(false); setChoice('') },
    intent: (prefs: Preferences): ReviewIntent | undefined => open && selected
      ? { agent: selected.kind, command: selected.kind === 'native' ? '' : agentLaunch(selected.kind, prefs, undefined, selected.command) }
      : undefined,
  }
}

type ReviewDraft = ReturnType<typeof useReviewDraft>

export function useSessionReviewControls(draft: ReviewDraft) {
  const id = useId()
  const { t } = useI18n()
  return {
    toggle: draft.available && <button type="button" className={`tt-pill tt-review-toggle${draft.open ? ' on' : ''}`} aria-expanded={draft.open} aria-controls={id} onClick={draft.toggle}>
      {t('session.review.toggle')}<ChevronDown />
    </button>,
    row: <div id={id} className="tt-review-row" hidden={!draft.open}>
      <div className="tt-review-agents" role="group" aria-labelledby={id + '-label'}>
        <strong id={id + '-label'}>{t('session.review.reviewer')}</strong>
        {draft.agents.map(item => <button key={item.kind} type="button" className={`tt-pill ico${draft.selected?.kind === item.kind ? ' on' : ''}`}
          title={item.displayName} aria-label={item.displayName} aria-pressed={draft.selected?.kind === item.kind} onClick={() => draft.setChoice(item.kind)}>
          <AgentLogo kind={item.kind} size={16} />
        </button>)}
      </div>
    </div>,
  }
}
