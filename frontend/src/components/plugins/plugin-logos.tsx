import { useState } from 'react'
import { GithubIcon, LinkIcon, PlugIcon } from '../../icons'
import { pluginViewAssetUrl } from './plugin-bridge'

type LogoProps = {
  pluginId?: string
  icon?: string
  connectorId?: string
  size?: number
  className?: string
}

const PLUGIN_FALLBACK_KEYS: Record<string, string> = {
  'roam.cron': 'cron',
  'roam.host-monitor': 'host-monitor',
  'roam.keepalive': 'keepalive',
  'roam.review-mesh': 'review-mesh',
  'roam.im-bridge': 'im-bridge',
}

function resolveLogoKey(icon?: string, connectorId?: string, pluginId?: string): string {
  const raw = (icon || '').trim()
  if (raw) return raw
  if (connectorId) return connectorId.trim().toLowerCase()
  if (pluginId && PLUGIN_FALLBACK_KEYS[pluginId]) return PLUGIN_FALLBACK_KEYS[pluginId]
  return ''
}

function isAssetPath(key: string): boolean {
  return key.includes('.') || key.includes('/')
}

function BuiltinLogoSvg({ name, size }: { name: string; size: number }) {
  switch (name) {
    case 'feishu':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <path d="M4.2 5.2c2.9 1.6 6.2 4.1 8.4 7.3L8.7 15.1C6.6 12.2 4.8 9.2 4.2 5.2Z" fill="#00D6B9" />
          <path d="M12.6 12.5c2.2-1.8 4.9-3.1 7.4-3.7-.7 3.7-2.8 7-6 9.1-1.9 1.3-4.2 2-6.5 2.1l5.1-7.5Z" fill="#3370FF" />
          <path d="M7.5 20c1.4-2.1 2.7-4.4 5.1-7.5L8.7 15.1C7.8 16.6 7.4 18.2 7.5 20Z" fill="#133C9A" />
        </svg>
      )
    case 'dingtalk':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#0089FF" />
          <path d="M16.9 7.4c-1.8.4-4.7-.1-6.9-1.1-.6-.3-1.2.2-1 1 .5 1.8 1.9 3.6 4.1 4.2-1.5.4-3.1.2-4.3-.2-.5-.2-.9.3-.7.8.6 1.5 2.1 2.6 4.1 2.8l-.8 3.2c-.1.4.4.7.7.4l4.8-5.1c.4-.4.1-1-.4-1h-1.8l2.5-4c.3-.5-.1-1.1-.7-1Z" fill="#FFFFFF" />
        </svg>
      )
    case 'email':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2.5" y="4.5" width="19" height="15" rx="3" fill="#2563EB" fillOpacity="0.16" stroke="#3B82F6" strokeWidth="1.6" />
          <path d="M3.5 6.5 12 13l8.5-6.5" stroke="#EF4444" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" />
          <path d="M3.5 17.5 9.2 12.2M20.5 17.5l-5.7-5.3" stroke="#3B82F6" strokeWidth="1.4" strokeLinecap="round" strokeOpacity="0.7" />
        </svg>
      )
    case 'slack':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <path d="M6.2 14.2a1.8 1.8 0 1 1-1.8-1.8h1.8v1.8Zm.9 0a1.8 1.8 0 1 1 3.6 0v4.6a1.8 1.8 0 1 1-3.6 0v-4.6Z" fill="#E01E5A" />
          <path d="M9.8 6.2a1.8 1.8 0 1 1 1.8-1.8v1.8H9.8Zm0 .9a1.8 1.8 0 1 1 0 3.6H5.2a1.8 1.8 0 1 1 0-3.6h4.6Z" fill="#36C5F0" />
          <path d="M17.8 9.8a1.8 1.8 0 1 1 1.8 1.8h-1.8V9.8Zm-.9 0a1.8 1.8 0 1 1-3.6 0V5.2a1.8 1.8 0 1 1 3.6 0v4.6Z" fill="#2EB67D" />
          <path d="M14.2 17.8a1.8 1.8 0 1 1-1.8 1.8v-1.8h1.8Zm0-.9a1.8 1.8 0 1 1 0-3.6h4.6a1.8 1.8 0 1 1 0 3.6h-4.6Z" fill="#ECB22E" />
        </svg>
      )
    case 'github':
      return <GithubIcon size={size} />
    case 'im-bridge':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#2563EB" fillOpacity="0.16" />
          <path d="M6 7.5A2.5 2.5 0 0 1 8.5 5h7A2.5 2.5 0 0 1 18 7.5v5a2.5 2.5 0 0 1-2.5 2.5h-4.2L8 18v-3h-.5A1.5 1.5 0 0 1 6 13.5v-6Z" fill="#3B82F6" />
          <circle cx="9.8" cy="10" r="1.1" fill="#FFFFFF" />
          <circle cx="12.5" cy="10" r="1.1" fill="#FFFFFF" />
          <circle cx="15.2" cy="10" r="1.1" fill="#67E8F9" />
        </svg>
      )
    case 'cron':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#6366F1" fillOpacity="0.16" />
          <circle cx="12" cy="12" r="6.8" stroke="#6366F1" strokeWidth="1.9" />
          <path d="M12 8.2V12l2.8 1.8" stroke="#818CF8" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
          <circle cx="17.5" cy="6.5" r="2" fill="#38BDF8" />
        </svg>
      )
    case 'host-monitor':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#10B981" fillOpacity="0.15" />
          <path d="M4.5 13h3.2l2.1-5.2 3.1 8.4 2.2-4.7 1.6 1.5h2.8" stroke="#10B981" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
          <circle cx="18.2" cy="7.2" r="1.6" fill="#34D399" />
        </svg>
      )
    case 'keepalive':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#F59E0B" fillOpacity="0.15" />
          <path d="M12 4.6 18 7.2v4.6c0 3.7-2.5 6.8-6 7.9-3.5-1.1-6-4.2-6-7.9V7.2L12 4.6Z" fill="#F59E0B" fillOpacity="0.24" stroke="#F59E0B" strokeWidth="1.7" strokeLinejoin="round" />
          <path d="M9 12.2h1.8l1.1-2.4 1.4 4.2 1-1.8H16" stroke="#10B981" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )
    case 'review-mesh':
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <rect x="2" y="2" width="20" height="20" rx="5.5" fill="#8B5CF6" fillOpacity="0.16" />
          <circle cx="8" cy="8.2" r="2.3" fill="#8B5CF6" />
          <circle cx="16.2" cy="8.2" r="2.3" fill="#38BDF8" />
          <circle cx="12.1" cy="16.2" r="2.3" fill="#A78BFA" />
          <path d="M10.2 8.2h3.7M9.1 10.3l2 3.9M15.1 10.3l-2 3.9" stroke="#8B5CF6" strokeWidth="1.6" strokeLinecap="round" />
        </svg>
      )
    default:
      return null
  }
}

export default function PluginLogo({ pluginId, icon, connectorId, size = 24, className }: LogoProps) {
  const [imgFailed, setImgFailed] = useState(false)
  const key = resolveLogoKey(icon, connectorId, pluginId)

  if (key && isAssetPath(key) && pluginId && !imgFailed) {
    const src = pluginViewAssetUrl(pluginId, key)
    if (src) {
      return (
        <img
          src={src}
          alt=""
          width={size}
          height={size}
          className={className ? `tt-plugin-logo-img ${className}` : 'tt-plugin-logo-img'}
          onError={() => setImgFailed(true)}
        />
      )
    }
  }

  const builtin = BuiltinLogoSvg({ name: key, size })
  if (builtin) return builtin
  return connectorId ? <LinkIcon size={Math.max(16, size - 4)} /> : <PlugIcon size={size} />
}
