import type { RefObject } from 'react'
import { CloseIcon, SearchIcon } from '../../icons'
import { useI18n } from '../../i18n'

export default function MobilePageSearch({ value, onChange, placeholder, resultCount, inputRef, onDismiss }: {
  value: string
  onChange: (value: string) => void
  placeholder: string
  resultCount?: string
  inputRef?: RefObject<HTMLInputElement | null>
  onDismiss?: () => void
}) {
  const { t } = useI18n()
  return (
    <form className="tt-mobile-page-search" role="search" autoComplete="off" onSubmit={(e) => e.preventDefault()}>
      <SearchIcon size={18} />
      <input ref={inputRef} type="search" name="page-search" value={value} onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder} aria-label={placeholder} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false}
        data-1p-ignore="true" data-lpignore="true" data-bwignore="true" />
      {value && resultCount && <span className="count">{resultCount}</span>}
      {(value || onDismiss) && <button type="button" aria-label={t(onDismiss ? 'common.cancel' : 'common.clear')}
        onClick={() => { onChange(''); if (onDismiss) onDismiss(); else inputRef?.current?.focus() }}>
        <CloseIcon size={16} />
      </button>}
    </form>
  )
}
