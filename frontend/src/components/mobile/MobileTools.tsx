import { useI18n } from '../../i18n'
import { SheetRow } from '../shell/MobileSheet'
import { ClockIcon } from '../../icons'
import { cronRoute } from '../../route-hash'
import { ICONS } from '../nav-icons'

export default function MobileTools({ onNav }: { onNav: (key: string) => void }) {
  const { t } = useI18n()
  return (
    <div className="tt-mme">
      <p className="tt-mobile-section-lead">{t('mobile.tools.lead')}</p>
      <div className="tt-mme-group">
        <SheetRow icon={<ClockIcon size={18} />} title={t('capabilities.tab.cron')} desc={t('mobile.tools.cron')} onClick={() => onNav(cronRoute)} />
        {(['files', 'browser', 'phone', 'capabilities'] as const).map((key) => (
          <SheetRow key={key} icon={ICONS[key]} title={t('nav.' + key)} desc={t('mobile.tools.' + key)} onClick={() => onNav(key)} />
        ))}
      </div>
    </div>
  )
}
