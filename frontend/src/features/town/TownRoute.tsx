import { Spin } from 'antd'
import { lazy, Suspense } from 'react'
import { useI18n } from '../../i18n'
import { ChevronLeft, CityIcon } from '../../icons'
import { useLayout } from '../../layout'
import './town.css'

// Strictly lazy-load the Three.js workspace only on desktop viewports so phones never download Three.js or init WebGL.
const TownWorkspace = lazy(() => import('./TownWorkspace'))

export default function TownRoute() {
  const { phone } = useLayout()
  const { t } = useI18n()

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
      <TownWorkspace />
    </Suspense>
  )
}
