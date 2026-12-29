import { Spin } from 'antd'
import { lazy, Suspense, useEffect, useState } from 'react'
import { useI18n } from '../../i18n'
import { ChevronLeft, CityIcon } from '../../icons'
import { useLayout } from '../../layout'
import './town.css'

// Strictly lazy-load the Three.js workspace only on desktop viewports so phones never download Three.js or init WebGL.
const TownWorkspace = lazy(() => import('./TownWorkspace'))
const TownVisitView = lazy(() => import('./visiting/TownVisitView'))

interface VisitHashTarget {
  cityId: string
  inviteCode?: string
  relayBaseUrl?: string
}

function parseVisitHash(hash: string): VisitHashTarget | null {
  const cleaned = (hash || '').replace(/^#/, '')
  const [pathPart, queryPart = ''] = cleaned.split('?')
  const match = /^\/town\/visit\/([^/]+)\/?$/.exec(pathPart)
  if (!match) return null
  let cityId = match[1]
  try {
    cityId = decodeURIComponent(cityId)
  } catch {
    // Keep raw segment if malformed percent encoding.
  }
  if (!cityId.trim()) return null
  const params = new URLSearchParams(queryPart)
  const invite = params.get('invite')?.trim() || undefined
  const relay = params.get('relay')?.trim() || undefined
  return { cityId, inviteCode: invite, relayBaseUrl: relay }
}

export default function TownRoute() {
  const { phone } = useLayout()
  const { t } = useI18n()
  const [visitTarget, setVisitTarget] = useState<VisitHashTarget | null>(() =>
    typeof window !== 'undefined' ? parseVisitHash(window.location.hash) : null,
  )

  useEffect(() => {
    const sync = () => setVisitTarget(parseVisitHash(window.location.hash))
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])

  if (phone) {
    return (
      <div className="town-phone-gate" data-testid="town-phone-gate">
        <span className="town-phone-gate-icon" aria-hidden="true">
          <CityIcon size={28} />
        </span>
        <h1>{t('town.desktopOnlyTitle')}</h1>
        <p>{t('town.desktopOnlyDesc')}</p>
        <a href="#/home" className="town-phone-gate-link">
          <ChevronLeft size={14} />
          <span>{t('town.backHome')}</span>
        </a>
      </div>
    )
  }

  return (
    <Suspense
      fallback={
        <div className="town-phone-gate">
          <Spin size="large" />
          <p>{t('town.loading')}</p>
        </div>
      }
    >
      {visitTarget ? (
        <TownVisitView
          cityId={visitTarget.cityId}
          inviteCode={visitTarget.inviteCode}
          relayBaseUrl={visitTarget.relayBaseUrl}
          onExit={() => {
            window.location.hash = '#/town'
          }}
        />
      ) : (
        <TownWorkspace />
      )}
    </Suspense>
  )
}
