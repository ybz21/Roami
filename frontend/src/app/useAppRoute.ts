import { useCallback, useEffect, useState } from 'react'
import { readAgentPage } from '../components/agent/workspace/agent-page-route'
import { cronRoute, getHashParams, normalizeRoute } from '../route-hash'

export function useAppRoute() {
  const [route, setRoute] = useState(() => normalizeRoute(location.hash.replace(/^#\/?/, '') || 'home'))
  const agentPage = readAgentPage(route)
  const agentParts = (agentPage?.origin || route).split('/')
  const agentCID = agentParts[0] === 'home' && agentParts[1] && agentParts[1] !== 'new' ? decodeURIComponent(agentParts[1]) : ''
  const agentBranch = agentParts[0] === 'home' && agentParts[2] ? decodeURIComponent(agentParts[2]) : ''
  const agentMessage = agentParts[0] === 'home' && agentParts[3] ? decodeURIComponent(agentParts[3]) : ''
  const tab = route.split('/')[0]                                  // 基础页（swarm/leave → swarm）
  const swarmSub = tab === 'swarm' && route.includes('/') ? decodeURIComponent(route.slice(route.indexOf('/') + 1)) : '' // 深链选中的团队
  const projectSub = tab === 'projects' && route.includes('/') ? decodeURIComponent(route.split('/')[1]) : '' // 深链选中的项目
  const projectView = tab === 'projects' ? route.split('/')[2] || '' : ''
  const projectSwarm = projectView === 'okr' && route.split('/')[3] === 'swarm'
  const projectNewTeam = projectView === 'team' && route.split('/')[3] === 'new'
  const pluginSub = tab === 'capabilities' ? route.slice('capabilities/'.length) : ''
  const inboxSub = tab === 'inbox' && route.includes('/') ? decodeURIComponent(route.slice(route.indexOf('/') + 1)) : '' // 从推送通知点进来要开的会话
  const settingsSub = tab === 'settings' && route.includes('/') ? route.slice(route.indexOf('/') + 1) : '' // 设置的哪一类（node/browser）
  const go = (k: string) => {
    const [path, extraQuery] = k.split('?')
    const params = getHashParams()
    if (extraQuery) {
      for (const [pk, pv] of new URLSearchParams(extraQuery).entries()) params.set(pk, pv)
    }
    const qs = params.toString()
    location.hash = '#/' + path + (qs ? '?' + qs : '')
  }
  const selectAgent = useCallback((cid: string, branch?: string, message?: string) => {
    const params = getHashParams().toString()
    const next = 'home/' + (cid ? encodeURIComponent(cid) + (branch ? '/' + encodeURIComponent(branch) + (message ? '/' + encodeURIComponent(message) : '') : '') : 'new')
    setRoute(next)
    location.hash = '#/' + next + (params ? '?' + params : '')
  }, [])
  useEffect(() => {
    const apply = () => {
      const raw = location.hash.replace(/^#\/?/, '') || 'home'
      const next = normalizeRoute(raw)
      const [path] = raw.split('?')
      if (path !== next && (next === cronRoute || next.startsWith(cronRoute + '/'))) {
        history.replaceState(history.state, '', '#/' + next + raw.slice(path.length))
      }
      setRoute(next)
    }
    apply()
    window.addEventListener('hashchange', apply)
    return () => window.removeEventListener('hashchange', apply)
  }, [])

  const soloName = tab === 'term' && route.includes('/') ? decodeURIComponent(route.slice(route.indexOf('/') + 1)) : ''
  return { route, setRoute, tab, go, selectAgent, agentPage, agentParts, agentCID, agentBranch, agentMessage, swarmSub, projectSub, projectView, projectSwarm, projectNewTeam, pluginSub, inboxSub, settingsSub, soloName }
}
export type AppRoute = ReturnType<typeof useAppRoute>
