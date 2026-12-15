import React, { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { App as AntApp } from 'antd'
import ErrorBoundary from './components/ErrorBoundary'
import AgentImprovement from './components/agent/rsi/AgentImprovement'
import { I18nProvider, useI18n } from './i18n'
import { RoamiLogo } from './icons'
import { ThemeProvider } from './theme'
import './index.css'
import './rsi-standalone.css'

function readRunId() {
  const hash = location.hash.replace(/^#\/?/, '')
  return hash.startsWith('runs/') ? decodeURIComponent(hash.slice('runs/'.length)) : ''
}

function OfflineRsiApp() {
  const { t, locale, setLocale } = useI18n()
  const [runId, setRunId] = useState(readRunId)

  useEffect(() => {
    const sync = () => setRunId(readRunId())
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [])

  const onRun = (id: string) => {
    location.hash = id ? '#/runs/' + encodeURIComponent(id) : '#/'
  }

  return (
    <div className="rsi-standalone-shell">
      <header className="rsi-standalone-head">
        <div className="rsi-standalone-brand">
          <RoamiLogo size={20} />
          <h1>{t('agent.experiment.pipeline')}</h1>
        </div>
        <button
          type="button"
          className="tt-act"
          onClick={() => setLocale(locale === 'zh-CN' ? 'en-US' : 'zh-CN')}
        >
          {locale === 'zh-CN' ? 'English' : '中文'}
        </button>
      </header>
      <main className="rsi-standalone-body">
        <AgentImprovement node={null} workflow runId={runId} onRun={onRun} />
      </main>
    </div>
  )
}

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <I18nProvider>
      <ThemeProvider>
        <AntApp>
          <ErrorBoundary>
            <OfflineRsiApp />
          </ErrorBoundary>
        </AntApp>
      </ThemeProvider>
    </I18nProvider>
  </React.StrictMode>,
)
