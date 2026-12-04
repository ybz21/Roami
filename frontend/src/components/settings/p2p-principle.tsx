// 打洞原理：设置页里的原生解释块（默认折叠）。
//
// 这张图不是诊断读数，而是帮助用户理解「为什么 STUN 不占带宽、带宽由路径决定」。
// 用 HTML/CSS 画，不贴图片：文案走 i18n，主题色走令牌，手机档自然回流。
import type { ReactNode } from 'react'
import { useI18n } from '../../i18n'
import { ChevronDown } from '../../icons'
import './p2p-principle.css'

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <li className="tt-p2p-step">
      <span className="tt-p2p-step-n" aria-hidden>{n}</span>
      <div className="tt-p2p-step-body">
        <h3>{title}</h3>
        {children}
      </div>
    </li>
  )
}

export function P2PPrinciple() {
  const { t } = useI18n()
  return (
    <details className="tt-p2p-principle">
      <summary>
        <span className="tt-p2p-principle-title">{t('settings.p2pPrinciple')}</span>
        <span className="tt-p2p-principle-hint">{t('settings.p2pPrincipleHint')}</span>
        <ChevronDown />
      </summary>
      <div className="tt-p2p-principle-body">
        <ol className="tt-p2p-steps">
          <Step n={1} title={t('settings.p2pPrincipleStep1')}>
            <div className="tt-p2p-flow">
              <span className="tt-p2p-node">{t('settings.p2pDiagramBrowserA')}</span>
              <span className="tt-p2p-arrow" aria-hidden />
              <span className="tt-p2p-node acc">{t('settings.p2pDiagramStun')}</span>
              <span className="tt-p2p-arrow" aria-hidden />
              <span className="tt-p2p-node">{t('settings.p2pDiagramNodeB')}</span>
            </div>
            <div className="tt-p2p-chips">
              <code>1.2.3.4:6000</code>
              <code>5.6.7.8:8000</code>
            </div>
            <p>{t('settings.p2pPrincipleStep1Help')}</p>
          </Step>

          <Step n={2} title={t('settings.p2pPrincipleStep2')}>
            <div className="tt-p2p-flow">
              <span className="tt-p2p-node">{t('settings.p2pDiagramBrowserA')}</span>
              <span className="tt-p2p-arrow" aria-hidden />
              <span className="tt-p2p-node acc">{t('settings.p2pDiagramSignal')}</span>
              <span className="tt-p2p-arrow" aria-hidden />
              <span className="tt-p2p-node">{t('settings.p2pDiagramNodeB')}</span>
            </div>
            <div className="tt-p2p-chips">
              <code>B′ 5.6.7.8:8000</code>
              <code>A′ 1.2.3.4:6000</code>
            </div>
            <p>{t('settings.p2pPrincipleStep2Help')}</p>
          </Step>

          <Step n={3} title={t('settings.p2pPrincipleStep3')}>
            <div className="tt-p2p-pipe">
              <span className="tt-p2p-node">{t('settings.p2pDiagramBrowserA')}</span>
              <span className="tt-p2p-wall" aria-hidden />
              <span className="tt-p2p-pipe-run"><span>{t('settings.p2pPrincipleDirect')}</span></span>
              <span className="tt-p2p-wall" aria-hidden />
              <span className="tt-p2p-node">{t('settings.p2pDiagramNodeB')}</span>
            </div>
            <div className="tt-p2p-relay">{t('settings.p2pPrincipleRelay')}</div>
            <p>{t('settings.p2pPrincipleStep3Help')}</p>
          </Step>
        </ol>

        <div className="tt-p2p-bandwidth">
          <h3>{t('settings.p2pPrincipleBandwidthTitle')}</h3>
          <div className="tt-p2p-bar direct"><span>{t('settings.p2pPrincipleDirectFormula')}</span></div>
          <div className="tt-p2p-bar relay"><span>{t('settings.p2pPrincipleRelayFormula')}</span></div>
          <p>{t('settings.p2pPrincipleNotFaster')}</p>
        </div>
      </div>
    </details>
  )
}