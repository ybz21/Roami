(() => {
  const pending = new Map()
  let seq = 0
  let bootstrapped = false

  function callHost(type, payload, timeoutMs = 20000) {
    return new Promise((resolve, reject) => {
      const reqId = `im-${++seq}`
      const timer = setTimeout(() => {
        if (!pending.has(reqId)) return
        pending.delete(reqId)
        reject(new Error('请求超时，请检查服务状态后重试'))
      }, timeoutMs)
      pending.set(reqId, {
        resolve: (v) => { clearTimeout(timer); resolve(v) },
        reject: (e) => { clearTimeout(timer); reject(e) },
      })
      window.parent.postMessage({ source: 'roami-plugin', type, reqId, payload }, '*')
    })
  }
  const runCmd = (command, args = {}, opts = {}) =>
    callHost('plugin:runCommand', { command, args, cacheable: !!opts.cacheable }, opts.timeoutMs)
  const toast = (level, text) => callHost('plugin:toast', { level, text }, 5000).catch(() => {})

  function openHostConfig() {
    void callHost('plugin:navigate', { target: 'capabilities/plugins/roam.im-bridge/config' }).catch((e) => {
      void toast('error', String(e?.message || e || '无法打开账号配置页'))
    })
  }

  function applyContext(ctx) {
    if (!ctx) return
    const root = document.documentElement
    if (ctx.theme) root.dataset.theme = ctx.theme
    if (ctx.tokens) {
      for (const [k, v] of Object.entries(ctx.tokens)) root.style.setProperty(k, v)
    }
    if (ctx.layout) {
      root.dataset.size = ctx.layout.size || 'large'
      root.dataset.pointer = ctx.layout.pointer || 'fine'
    }
  }

  window.addEventListener('message', (event) => {
    const msg = event.data
    if (!msg || msg.source !== 'roami-host') return
    if (msg.type === 'host:init' || msg.type === 'host:context') {
      applyContext(msg.context)
      if (!bootstrapped) void bootstrap()
      return
    }
    if (msg.type === 'host:response' && pending.has(msg.reqId)) {
      const { resolve, reject } = pending.get(msg.reqId)
      pending.delete(msg.reqId)
      if (msg.ok) resolve(msg.data)
      else reject(new Error(msg.error || 'HOST_ERROR'))
    }
  })

  const LOGOS = {
    feishu: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><path d="M4.2 5.2c2.9 1.6 6.2 4.1 8.4 7.3L8.7 15.1C6.6 12.2 4.8 9.2 4.2 5.2Z" fill="#00D6B9"/><path d="M12.6 12.5c2.2-1.8 4.9-3.1 7.4-3.7-.7 3.7-2.8 7-6 9.1-1.9 1.3-4.2 2-6.5 2.1l5.1-7.5Z" fill="#3370FF"/><path d="M7.5 20c1.4-2.1 2.7-4.4 5.1-7.5L8.7 15.1C7.8 16.6 7.4 18.2 7.5 20Z" fill="#133C9A"/></svg>',
    dingtalk: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><rect x="2" y="2" width="20" height="20" rx="5.5" fill="#0089FF"/><path d="M16.9 7.4c-1.8.4-4.7-.1-6.9-1.1-.6-.3-1.2.2-1 1 .5 1.8 1.9 3.6 4.1 4.2-1.5.4-3.1.2-4.3-.2-.5-.2-.9.3-.7.8.6 1.5 2.1 2.6 4.1 2.8l-.8 3.2c-.1.4.4.7.7.4l4.8-5.1c.4-.4.1-1-.4-1h-1.8l2.5-4c.3-.5-.1-1.1-.7-1Z" fill="#fff"/></svg>',
    email: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><rect x="2.5" y="4.5" width="19" height="15" rx="3" fill="#2563EB" fill-opacity="0.16" stroke="#3B82F6" stroke-width="1.6"/><path d="M3.5 6.5 12 13l8.5-6.5" stroke="#EF4444" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg>',
    slack: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><path d="M6.2 14.2a1.8 1.8 0 1 1-1.8-1.8h1.8v1.8Zm.9 0a1.8 1.8 0 1 1 3.6 0v4.6a1.8 1.8 0 1 1-3.6 0v-4.6Z" fill="#E01E5A"/><path d="M9.8 6.2a1.8 1.8 0 1 1 1.8-1.8v1.8H9.8Zm0 .9a1.8 1.8 0 1 1 0 3.6H5.2a1.8 1.8 0 1 1 0-3.6h4.6Z" fill="#36C5F0"/><path d="M17.8 9.8a1.8 1.8 0 1 1 1.8 1.8h-1.8V9.8Zm-.9 0a1.8 1.8 0 1 1-3.6 0V5.2a1.8 1.8 0 1 1 3.6 0v4.6Z" fill="#2EB67D"/><path d="M14.2 17.8a1.8 1.8 0 1 1-1.8 1.8v-1.8h1.8Zm0-.9a1.8 1.8 0 1 1 0-3.6h4.6a1.8 1.8 0 1 1 0 3.6h-4.6Z" fill="#ECB22E"/></svg>',
  }
  // Official brand path data (same as frontend AgentLogo); brand marks keep their own colors.
  const CLAUDE_MARK = 'm4.7144 15.9555 4.7174-2.6471.079-.2307-.079-.1275h-.2307l-.7893-.0486-2.6956-.0729-2.3375-.0971-2.2646-.1214-.5707-.1215-.5343-.7042.0546-.3522.4797-.3218.686.0608 1.5179.1032 2.2767.1578 1.6514.0972 2.4468.255h.3886l.0546-.1579-.1336-.0971-.1032-.0972L6.973 9.8356l-2.55-1.6879-1.3356-.9714-.7225-.4918-.3643-.4614-.1578-1.0078.6557-.7225.8803.0607.2246.0607.8925.686 1.9064 1.4754 2.4893 1.8336.3643.3035.1457-.1032.0182-.0728-.164-.2733-1.3539-2.4467-1.445-2.4893-.6435-1.032-.17-.6194c-.0607-.255-.1032-.4674-.1032-.7285L6.287.1335 6.6997 0l.9957.1336.419.3642.6192 1.4147 1.0018 2.2282 1.5543 3.0296.4553.8985.2429.8318.091.255h.1579v-.1457l.1275-1.706.2368-2.0947.2307-2.6957.0789-.7589.3764-.9107.7468-.4918.5828.2793.4797.686-.0668.4433-.2853 1.8517-.5586 2.9021-.3643 1.9429h.2125l.2429-.2429.9835-1.3053 1.6514-2.0643.7286-.8196.85-.9046.5464-.4311h1.0321l.759 1.1293-.34 1.1657-1.0625 1.3478-.8804 1.1414-1.2628 1.7-.7893 1.36.0729.1093.1882-.0183 2.8535-.607 1.5421-.2794 1.8396-.3157.8318.3886.091.3946-.3278.8075-1.967.4857-2.3072.4614-3.4364.8136-.0425.0304.0486.0607 1.5482.1457.6618.0364h1.621l3.0175.2247.7892.522.4736.6376-.079.4857-1.2142.6193-1.6393-.3886-3.825-.9107-1.3113-.3279h-.1822v.1093l1.0929 1.0686 2.0035 1.8092 2.5075 2.3314.1275.5768-.3218.4554-.34-.0486-2.2039-1.6575-.85-.7468-1.9246-1.621h-.1275v.17l.4432.6496 2.3436 3.5214.1214 1.0807-.17.3521-.6071.2125-.6679-.1214-1.3721-1.9246L14.38 17.959l-1.1414-1.9428-.1397.079-.674 7.2552-.3156.3703-.7286.2793-.6071-.4614-.3218-.7468.3218-1.4753.3886-1.9246.3157-1.53.2853-1.9004.17-.6314-.0121-.0425-.1397.0182-1.4328 1.9672-2.1796 2.9446-1.7243 1.8456-.4128.164-.7164-.3704.0667-.6618.4008-.5889 2.386-3.0357 1.4389-1.882.929-1.0868-.0062-.1579h-.0546l-6.3385 4.1164-1.1293.1457-.4857-.4554.0608-.7467.2307-.2429 1.9064-1.3114Z'
  const CODEX_MARK = 'M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0 .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66zM8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998v2.9994l-2.5974 1.4997-2.6067-1.4997Z'
  const UI_ICONS = {
    session: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>',
    check: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>',
    user: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="8" r="3.6"/><path d="M4.5 20a7.5 7.5 0 0 1 15 0"/></svg>',
    bot: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="8" width="16" height="11" rx="3"/><path d="M12 4.5V8"/><circle cx="12" cy="3.4" r="1.2"/><path d="M9 13h.01"/><path d="M15 13h.01"/></svg>',
    arrow: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12h14"/><path d="m13 5 7 7-7 7"/></svg>',
    image: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m21 15-5-5L5 21"/></svg>',
    file: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>',
    audio: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><line x1="12" y1="19" x2="12" y2="22"/></svg>',
    close: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>',
    stop: '<svg class="im-ic" viewBox="0 0 24 24" aria-hidden="true"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>',
  }

  function agentKindOf(rawAgent) {
    return String(rawAgent || '').split(' · ')[0].trim().toLowerCase()
  }

  function agentMarkHTML(rawAgent) {
    const kind = agentKindOf(rawAgent)
    if (kind === 'claude' || kind === 'codex') {
      const fill = kind === 'claude' ? 'var(--brand-claude)' : 'var(--brand-codex)'
      return `<svg class="im-mark" viewBox="0 0 24 24" aria-hidden="true" fill="${fill}"><path d="${kind === 'claude' ? CLAUDE_MARK : CODEX_MARK}"/></svg>`
    }
    return UI_ICONS.bot
  }

  function agentAvatarHTML(rawAgent) {
    return `<span class="im-av agent" aria-hidden="true">${agentMarkHTML(rawAgent)}</span>`
  }

  function selfAvatarHTML(senderName) {
    const name = String(senderName || '').trim()
    const initial = name && name !== '我' ? Array.from(name)[0] : ''
    return `<span class="im-av me" aria-hidden="true">${initial ? esc(initial) : UI_ICONS.user}</span>`
  }

  function peerAvatarHTML(senderName) {
    const name = String(senderName || '').trim() || '?'
    return `<span class="im-av peer" style="background:${avatarColor(name)}" aria-hidden="true">${esc(Array.from(name)[0])}</span>`
  }

  const GENERIC_AGENT_LABELS = new Set(['', 'agent', 'approved', 'true', '1', 'human', 'human_ui', 'agent_approved'])
  const AGENT_KIND_DISPLAY = {
    claude: 'Claude',
    codex: 'Codex',
    antigravity: 'Antigravity',
    gemini: 'Gemini',
    opencode: 'OpenCode',
    mcode: 'MCode',
    pi: 'Pi',
    native: 'Roami Agent',
    roami: 'Roami Agent',
    home: '首页智能体',
    worker: '子任务',
    research: '调研',
    concierge: 'IM 管家',
  }

  function formatAgentDisplayName(rawAgent) {
    const clean = String(rawAgent || '').trim()
    if (!clean || GENERIC_AGENT_LABELS.has(clean.toLowerCase())) return ''
    const parts = clean.split(' · ').map((part) => {
      const key = part.trim().toLowerCase()
      return AGENT_KIND_DISPLAY[key] || part.trim()
    }).filter(Boolean)
    return parts.join(' · ')
  }

  function formatSessionMeta(sessionId, sessionLabel) {
    const id = String(sessionId || '').trim()
    const label = String(sessionLabel || '').trim()
    if (!id && !label) return null
    const text = label || id
    const full = label && id && label !== id ? `${label} (${id})` : text
    return { id, label, text, full, title: `来源会话：${full}`, key: (id || label).toLowerCase() }
  }

  // A button so touch users can expand the truncated session name (no tooltip on coarse pointers).
  function sessionChipHTML(session) {
    return `<button type="button" class="im-session-chip" data-full="${esc(session.full)}" data-short="${esc(session.text)}" aria-expanded="false" aria-label="${esc(session.title)}" title="${esc(session.title)}">${UI_ICONS.session}<span>${esc(session.text)}</span></button>`
  }

  function approvedHTML(text) {
    return `<span class="im-approved">${UI_ICONS.check}<span>${esc(text)}</span></span>`
  }

  document.addEventListener('click', (ev) => {
    const chip = ev.target instanceof Element ? ev.target.closest('.im-session-chip') : null
    if (!chip) return
    const expanded = chip.getAttribute('aria-expanded') === 'true'
    chip.setAttribute('aria-expanded', expanded ? 'false' : 'true')
    chip.classList.toggle('expanded', !expanded)
    const span = chip.querySelector('span')
    if (span) span.textContent = expanded ? chip.dataset.short || '' : chip.dataset.full || ''
  })

  function getOutboundOrigin(m) {
    if (!m || m.direction !== 'outbound') return null
    const rawOrigin = String(m.send_origin || '').trim().toLowerCase()
    const rawAgent = String(m.via_agent || '').trim()
    const session = formatSessionMeta(m.agent_session_id, m.agent_session_label)
    const isAgent = rawOrigin === 'agent' || rawOrigin === 'agent_approved' || (rawOrigin === '' && (!!rawAgent || !!session))
    if (isAgent) {
      // Legacy records without send_origin stored approvals as via_agent="approved".
      const approved = rawOrigin === 'agent_approved' || (rawOrigin === '' && rawAgent.toLowerCase() === 'approved')
      const agentName = formatAgentDisplayName(rawAgent)
      const namePart = agentName ? `（${agentName}）` : ''
      const sessPart = session ? `，${session.title}` : ''
      return {
        kind: 'agent',
        approved,
        agentName,
        session,
        tooltip: (approved ? `由 Agent${namePart} 起草并经你审批发送` : `由 Agent${namePart} 代发`) + sessPart,
        groupKey: `agent:${approved ? 'approved' : 'direct'}:${agentName.toLowerCase()}:${session ? session.key : ''}`,
      }
    }
    return { kind: 'human', session: null, approved: false, agentName: '', tooltip: '由你本人发送', groupKey: 'human' }
  }

  const ONBOARD_ITEMS = [
    { id: 'feishu', name: '飞书 (Feishu)', desc: '前往统一账号配置页绑定多公司飞书账号，支持同事消歧与机器人管家。', cta: '配置飞书' },
    { id: 'dingtalk', name: '钉钉 (DingTalk)', desc: '多组织 OAuth 接入，支持私聊/群聊收发与告警联动。', cta: '配置钉钉' },
    { id: 'email', name: '邮箱 (IMAP / SMTP)', desc: '内置 Gmail、腾讯/阿里/网易企业邮预设，多账号实时收发。', cta: '配置邮箱' },
    { id: 'slack', name: 'Slack', desc: '多工作区频道与私聊同步，支持团队消息回复与每日汇总。', cta: '配置 Slack' },
  ]
  const AVATAR_COLORS = ['#6284da', '#57a99c', '#b384c3', '#db9b61', '#788ba5']

  const state = {
    accounts: [],
    allChats: [],
    chats: [],
    filterUnread: 'all',
    filterSource: 'all',
    selectedChatKey: '',
    messages: [],
    messagesByChat: {},
    pendingItems: [],
    approvalDrafts: {},
    approvalsInFlight: new Set(),
    mainView: 'inbox',
    missingSendScope: null,
    drawerTab: 'rules',
    ruleView: 'visual',
    pendingAttachment: null,
    sending: false,
    policyDraft: {
      accountId: '',
      sendPolicy: 'confirm',
      whitelist: [],
      requireConfirm: [],
    },
  }

  let scopePollTimer = null

  function clearScopePoll() {
    if (scopePollTimer) {
      clearInterval(scopePollTimer)
      scopePollTimer = null
    }
  }

  function isMissingScopeError(err) {
    const raw = String(err?.message || err || '')
    const lower = raw.toLowerCase()
    return lower.includes('missing_scope') ||
      (lower.includes('send_as_user') && (lower.includes('scope') || lower.includes('permission') || lower.includes('权限')))
  }

  async function handleMissingSendScope(accountId) {
    const acc = state.accounts.find((a) => a.id === accountId)
    clearScopePoll()
    state.missingSendScope = {
      accountId,
      accountName: acc?.name || accountId,
      authUrl: '',
      statusMsg: '',
      loading: false,
    }
    renderPendingBanner()
    await toast('warning', '当前账号缺少本人发信权限，请点击下方「一键补齐发信权限」完成授权')
  }

  async function requestSendScopeGrant(accountId) {
    if (!accountId || !state.missingSendScope) return
    clearScopePoll()
    state.missingSendScope.loading = true
    state.missingSendScope.statusMsg = '正在获取飞书发信授权链接...'
    renderPendingBanner()
    try {
      const job = await runCmd('im-bridge.oauth-start', {
        account_id: accountId,
        step: 'login',
        scopes: 'im:message.send_as_user',
      })
      if (!state.missingSendScope || state.missingSendScope.accountId !== accountId) return
      state.missingSendScope.loading = false
      if (job?.state === 'completed') {
        state.missingSendScope = null
        renderPendingBanner()
        await toast('success', '本人发信权限已补齐，可重新发送消息')
        return
      }
      const nextUrl = job?.authorization_url || job?.application_url
      if (nextUrl) {
        state.missingSendScope.authUrl = nextUrl
        state.missingSendScope.statusMsg = job.message || '请打开授权链接完成飞书发信授权，完成后自动生效'
        renderPendingBanner()
        let attempts = 0
        let pollInFlight = false
        scopePollTimer = setInterval(async () => {
          if (pollInFlight) return
          attempts += 1
          if (attempts > 60 || !state.missingSendScope || state.missingSendScope.accountId !== accountId) {
            clearScopePoll()
            return
          }
          pollInFlight = true
          try {
            const st = await runCmd('im-bridge.oauth-status', { account_id: accountId }, { timeoutMs: 45000 })
            if (!state.missingSendScope || state.missingSendScope.accountId !== accountId) {
              clearScopePoll()
              return
            }
            if (st?.state === 'completed') {
              clearScopePoll()
              state.missingSendScope = null
              renderPendingBanner()
              await toast('success', '本人发信权限已补齐，可重新发送消息')
            } else if (st?.state === 'failed') {
              clearScopePoll()
              state.missingSendScope.statusMsg = st.message || '授权未完成，请重试'
              renderPendingBanner()
            } else if (st?.authorization_url || st?.application_url) {
              const updatedUrl = st.authorization_url || st.application_url
              if (updatedUrl !== state.missingSendScope.authUrl || st.message !== state.missingSendScope.statusMsg) {
                state.missingSendScope.authUrl = updatedUrl
                state.missingSendScope.statusMsg = st.message || state.missingSendScope.statusMsg
                renderPendingBanner()
              }
            }
          } catch {} finally {
            pollInFlight = false
          }
        }, 2000)
        return
      }
      state.missingSendScope.statusMsg = job?.message || '获取授权链接失败，请重试'
      renderPendingBanner()
      await toast('error', state.missingSendScope.statusMsg)
    } catch (e) {
      if (state.missingSendScope && state.missingSendScope.accountId === accountId) {
        state.missingSendScope.loading = false
        state.missingSendScope.statusMsg = String(e?.message || e || '获取授权链接失败')
        renderPendingBanner()
      }
      await toast('error', String(e?.message || e))
    }
  }

  function renderScopeNotice(banner) {
    if (!banner) return
    const scopeNotice = state.missingSendScope
    if (!scopeNotice) {
      banner.hidden = true
      banner.innerHTML = ''
      return
    }
    banner.hidden = false
    banner.innerHTML = ''

    const row = document.createElement('div')
    row.className = 'im-confirm-item'
    const info = document.createElement('div')
    const accLabel = scopeNotice.accountName ? `（${esc(scopeNotice.accountName)}）` : ''
    info.innerHTML = `<span class="im-pill warn">缺少发信权限</span> <strong>当前账号缺少本人发信权限${accLabel}</strong>${scopeNotice.statusMsg ? ` · ${esc(scopeNotice.statusMsg)}` : ''}`
    const ops = document.createElement('div')
    ops.className = 'im-actions'

    if (scopeNotice.authUrl) {
      const safeUrl = sanitizeHref(scopeNotice.authUrl)
      if (safeUrl) {
        const link = document.createElement('a')
        link.className = 'im-btn primary'
        link.href = safeUrl
        link.target = '_blank'
        link.rel = 'noopener noreferrer'
        link.textContent = '打开授权链接'
        ops.appendChild(link)
      }
    }

    const grantBtn = document.createElement('button')
    grantBtn.type = 'button'
    grantBtn.className = scopeNotice.authUrl ? 'im-btn ghost' : 'im-btn primary'
    grantBtn.disabled = !!scopeNotice.loading
    grantBtn.textContent = scopeNotice.loading ? '获取中...' : (scopeNotice.authUrl ? '重新获取链接' : '一键补齐发信权限')
    grantBtn.onclick = () => void requestSendScopeGrant(scopeNotice.accountId)

    const closeBtn = document.createElement('button')
    closeBtn.type = 'button'
    closeBtn.className = 'im-btn ghost'
    closeBtn.textContent = '关闭'
    closeBtn.onclick = () => {
      clearScopePoll()
      state.missingSendScope = null
      renderPendingBanner()
    }

    ops.appendChild(grantBtn)
    ops.appendChild(closeBtn)
    row.appendChild(info)
    row.appendChild(ops)
    banner.appendChild(row)
  }

  function renderPendingBanner() {
    renderScopeNotice(document.getElementById('pendingBanner'))
    renderScopeNotice(document.getElementById('approvalsScopeBanner'))
  }

  function formatApprovalTime(raw) {
    if (!raw) return ''
    const ms = typeof raw === 'number' ? raw : Date.parse(raw)
    if (!Number.isFinite(ms)) return ''
    const d = new Date(ms)
    const now = new Date()
    const pad = (n) => String(n).padStart(2, '0')
    const hhmm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
    return d.toDateString() === now.toDateString()
      ? hhmm
      : `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hhmm}`
  }

  function syncMainViewVisibility() {
    const hasAccounts = state.accounts.length > 0
    const viewSwitch = document.getElementById('viewSwitch')
    if (viewSwitch) viewSwitch.hidden = !hasAccounts
    document.getElementById('onboardingView').hidden = hasAccounts
    document.getElementById('inboxSplit').hidden = !hasAccounts || state.mainView !== 'inbox'
    document.getElementById('approvalsView').hidden = !hasAccounts || state.mainView !== 'approvals'
  }

  function setMainView(view) {
    state.mainView = view === 'approvals' ? 'approvals' : 'inbox'
    document.querySelectorAll('#viewSwitch button[data-view]').forEach((btn) => {
      const active = btn.dataset.view === state.mainView
      btn.classList.toggle('active', active)
      btn.setAttribute('aria-selected', active ? 'true' : 'false')
    })
    syncMainViewVisibility()
    if (state.mainView === 'approvals') renderApprovalsView()
  }

  function formatMediaLocalText(kind, name) {
    const clean = String(name || '').trim()
    if (kind === 'image') return `[Image: ${clean || 'image'}]`
    if (kind === 'file') return `<file name="${clean.replace(/["<>]/g, '') || 'file'}"/>`
    if (kind === 'audio') return `[Audio: ${clean || 'voice'}]`
    return ''
  }

  function mediaKindLabel(kind) {
    return { image: '图片', file: '文件', audio: '语音' }[kind] || '附件'
  }

  function mediaKindIconHTML(kind) {
    if (kind === 'image') return UI_ICONS.image
    if (kind === 'audio') return UI_ICONS.audio
    return UI_ICONS.file
  }

  function optimisticallyAppendSentMessage(item, textToSend, rec) {
    const nowMs = Date.now()
    const chatKey = `${item.account_id}:${item.chat_id}`
    const origin = rec?.send_origin || 'agent_approved'
    const viaAgent = origin === 'human_ui' || origin === 'human' ? '' : (rec?.via_agent || item.via_agent || 'agent')
    const sessId = origin === 'human_ui' || origin === 'human' ? '' : (rec?.agent_session_id || item.agent_session_id || '')
    const sessLabel = origin === 'human_ui' || origin === 'human' ? '' : (rec?.agent_session_label || item.agent_session_label || '')
    const mediaKind = rec?.media_kind || item.media_kind || ''
    const mediaName = rec?.media_name || item.media_name || ''

    const toAppend = []
    if (mediaKind) {
      const mId = rec?.media_message_id || (!textToSend ? rec?.message_id : '') || `opt-m-${nowMs}`
      toAppend.push({
        id: mId,
        message_id: mId,
        account_id: item.account_id,
        platform: item.platform,
        chat_id: item.chat_id,
        chat_name: item.chat_name || item.chat_id,
        direction: 'outbound',
        sender_name: '我',
        text: formatMediaLocalText(mediaKind, mediaName),
        created_at_ms: nowMs,
        send_origin: origin,
        via_agent: viaAgent,
        agent_session_id: sessId,
        agent_session_label: sessLabel,
      })
    }
    if (textToSend) {
      const tId = rec?.message_id || `opt-${nowMs + 1}`
      toAppend.push({
        id: tId,
        message_id: tId,
        account_id: item.account_id,
        platform: item.platform,
        chat_id: item.chat_id,
        chat_name: item.chat_name || item.chat_id,
        direction: 'outbound',
        sender_name: '我',
        text: textToSend,
        created_at_ms: toAppend.length ? nowMs + 1 : nowMs,
        send_origin: origin,
        via_agent: viaAgent,
        agent_session_id: sessId,
        agent_session_label: sessLabel,
      })
    }
    if (!toAppend.length) return

    if (Array.isArray(state.messagesByChat[chatKey])) {
      const next = [...state.messagesByChat[chatKey]]
      for (const msg of toAppend) {
        const exists = next.some((m) => {
          const existingId = m.message_id || m.id
          return existingId && existingId === msg.message_id
        })
        if (!exists) next.push(msg)
      }
      state.messagesByChat[chatKey] = next
      if (state.selectedChatKey === chatKey) {
        state.messages = next
        renderMessages()
      }
    }
    const lastMsg = toAppend[toAppend.length - 1]
    const updateChatLast = (list) => list.map((c) => (
      c.account_id === item.account_id && c.chat_id === item.chat_id
        ? { ...c, last_message: lastMsg }
        : c
    ))
    state.allChats = updateChatLast(state.allChats)
    state.chats = updateChatLast(state.chats)
    renderConvList()
  }

  function openChatFromApproval(item) {
    setMainView('inbox')
    let chat = state.allChats.find((c) => c.account_id === item.account_id && c.chat_id === item.chat_id)
    if (chat && !state.chats.some((c) => c.account_id === chat.account_id && c.chat_id === chat.chat_id)) {
      state.filterSource = 'all'
      const sel = document.getElementById('sourceFilter')
      if (sel) sel.value = 'all'
      state.chats = state.allChats
      updateChatListMeta()
      renderConvList()
    }
    if (!chat) {
      chat = {
        account_id: item.account_id,
        chat_id: item.chat_id,
        name: item.chat_name || item.chat_id,
        platform: item.platform,
        chat_type: 'p2p',
      }
      void selectChat(chat, true)
      return
    }
    void selectChat(chat)
  }

  function renderApprovalsView() {
    const items = state.pendingItems || []
    const badge = document.getElementById('approvalsBadge')
    if (badge) {
      badge.hidden = items.length === 0
      badge.textContent = String(items.length)
    }
    const countMeta = document.getElementById('approvalsCountMeta')
    if (countMeta) {
      countMeta.textContent = items.length > 0 ? `${items.length} 条待确认` : ''
    }
    const listEl = document.getElementById('approvalsList')
    if (!listEl) return
    if (!items.length) {
      listEl.innerHTML = '<div class="im-empty">暂无待审批发信</div>'
      return
    }
    listEl.innerHTML = ''
    items.forEach((item) => {
      const card = document.createElement('article')
      card.className = 'im-approval-card'

      const acc = state.accounts.find((a) => a.id === item.account_id)
      const accName = item.account_name || acc?.name || item.account_id
      const targetName = item.chat_name || item.chat_id
      const logo = (LOGOS[item.platform] || LOGOS.feishu).replace(/width="20" height="20"/, 'width="16" height="16"')
      const timeLabel = formatApprovalTime(item.created_at)

      const head = document.createElement('div')
      head.className = 'im-approval-card-head'
      const agentName = formatAgentDisplayName(item.via_agent) || 'Agent'
      const sessionMeta = formatSessionMeta(item.agent_session_id, item.agent_session_label)
      head.innerHTML = `
        <div class="im-approval-who">
          ${agentAvatarHTML(item.via_agent)}
          <div class="im-approval-who-text">
            <div class="im-approval-title"><b>${esc(agentName)}</b> 想以你的身份发送</div>
            <div class="im-approval-route">
              <span class="im-approval-logo">${logo}</span>
              <span class="im-approval-sender">${esc(platformName(item.platform))} · ${esc(accName)}</span>
              <span class="im-approval-arrow">${UI_ICONS.arrow}</span>
              <span class="im-approval-target">${esc(targetName)}</span>
              ${sessionMeta ? `<span class="im-dot" aria-hidden="true">·</span>${sessionChipHTML(sessionMeta)}` : ''}
            </div>
          </div>
        </div>
        ${timeLabel ? `<time class="im-approval-time">${esc(timeLabel)}</time>` : ''}
      `

      const hasMedia = !!item.media_kind
      let mediaBox = null
      if (hasMedia) {
        mediaBox = document.createElement('div')
        mediaBox.className = 'im-approval-attach'
        const displayName = item.media_name || item.media_path || mediaKindLabel(item.media_kind)
        const showPath = item.media_path && item.media_path !== displayName
        mediaBox.innerHTML = `
          <span class="im-approval-attach-ic">${mediaKindIconHTML(item.media_kind)}</span>
          <div class="im-approval-attach-info">
            <div class="im-approval-attach-r1">
              <span class="im-pill accent">${esc(mediaKindLabel(item.media_kind))}</span>
              <strong class="im-approval-attach-name">${esc(displayName)}</strong>
            </div>
            ${showPath ? `<div class="im-approval-attach-path">${esc(item.media_path)}</div>` : ''}
          </div>
        `
      }

      const textarea = document.createElement('textarea')
      textarea.className = 'im-approval-text'
      textarea.rows = hasMedia && !item.text ? 2 : 3
      textarea.setAttribute('aria-label', '待发送消息内容')
      if (hasMedia) {
        textarea.placeholder = '可选：附带文字说明（留空则仅发送附件）'
      }
      textarea.value = Object.prototype.hasOwnProperty.call(state.approvalDrafts, item.confirm_id)
        ? state.approvalDrafts[item.confirm_id]
        : (item.text || '')
      textarea.addEventListener('input', () => {
        state.approvalDrafts[item.confirm_id] = textarea.value
      })

      const actions = document.createElement('div')
      actions.className = 'im-approval-actions'

      const viewBtn = document.createElement('button')
      viewBtn.type = 'button'
      viewBtn.className = 'im-btn ghost'
      viewBtn.textContent = '查看会话'
      viewBtn.onclick = () => openChatFromApproval(item)

      const rightOps = document.createElement('div')
      rightOps.className = 'im-approval-actions-right'

      const cancelBtn = document.createElement('button')
      cancelBtn.type = 'button'
      cancelBtn.className = 'im-btn ghost'
      cancelBtn.textContent = '取消'

      const okBtn = document.createElement('button')
      okBtn.type = 'button'
      okBtn.className = 'im-btn primary'
      okBtn.textContent = '确认发送'

      const busy = state.approvalsInFlight.has(item.confirm_id)
      if (busy) {
        okBtn.disabled = true
        okBtn.textContent = '发送中…'
        cancelBtn.disabled = true
        textarea.disabled = true
      }

      cancelBtn.onclick = async () => {
        if (state.approvalsInFlight.has(item.confirm_id)) return
        state.approvalsInFlight.add(item.confirm_id)
        cancelBtn.disabled = true
        okBtn.disabled = true
        textarea.disabled = true
        try {
          await runCmd('im-bridge.pending-cancel', { confirm_id: item.confirm_id }, { timeoutMs: 20000 })
          delete state.approvalDrafts[item.confirm_id]
          state.pendingItems = state.pendingItems.filter((p) => p.confirm_id !== item.confirm_id)
          renderApprovalsView()
          void toast('success', '已取消待审批发信')
        } catch (err) {
          void toast('error', String(err?.message || err))
        } finally {
          state.approvalsInFlight.delete(item.confirm_id)
          if (cancelBtn.isConnected) {
            cancelBtn.disabled = false
            okBtn.disabled = false
            textarea.disabled = false
          }
        }
      }

      okBtn.onclick = async () => {
        if (state.approvalsInFlight.has(item.confirm_id)) return
        const textToSend = textarea.value.trim()
        if (!textToSend && !hasMedia) {
          void toast('warning', '发送内容不能为空')
          textarea.focus()
          return
        }
        state.approvalsInFlight.add(item.confirm_id)
        okBtn.disabled = true
        okBtn.textContent = '发送中…'
        cancelBtn.disabled = true
        textarea.disabled = true
        try {
          const rec = await runCmd(
            'im-bridge.confirm-send',
            {
              confirm_id: item.confirm_id,
              confirm_token: item.confirm_token,
              text: textToSend,
            },
            { timeoutMs: hasMedia ? 90000 : 35000 },
          )
          if (state.missingSendScope && state.missingSendScope.accountId === item.account_id) {
            clearScopePoll()
            state.missingSendScope = null
            renderPendingBanner()
          }
          delete state.approvalDrafts[item.confirm_id]
          state.pendingItems = state.pendingItems.filter((p) => p.confirm_id !== item.confirm_id)
          optimisticallyAppendSentMessage(item, textToSend, rec)
          renderApprovalsView()
          void toast('success', rec?.message_id ? `已发送 (${rec.message_id})` : '已发送')
          void bootstrap(false)
        } catch (err) {
          if (isMissingScopeError(err)) {
            void handleMissingSendScope(item.account_id)
          } else {
            void toast('error', String(err?.message || err))
          }
        } finally {
          state.approvalsInFlight.delete(item.confirm_id)
          if (okBtn.isConnected) {
            okBtn.disabled = false
            okBtn.textContent = '确认发送'
            cancelBtn.disabled = false
            textarea.disabled = false
          }
        }
      }

      rightOps.appendChild(cancelBtn)
      rightOps.appendChild(okBtn)
      actions.appendChild(viewBtn)
      actions.appendChild(rightOps)

      card.appendChild(head)
      if (mediaBox) card.appendChild(mediaBox)
      card.appendChild(textarea)
      card.appendChild(actions)
      listEl.appendChild(card)
    })
  }

  const platformName = (p) => ({ feishu: '飞书', dingtalk: '钉钉', email: '邮箱', slack: 'Slack', github: 'GitHub' }[p] || p)
  const policyLabel = (p) => ({ confirm: '每次确认', whitelist: '白名单直发，其余确认', draft: '仅草稿' }[p] || p)
  const chatTypeLabel = (t, p) => p === 'email' ? '邮件' : ({ p2p: '私聊', group: '群聊' }[t] || '会话')
  const esc = (s) => String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

  function normalizeMatchKey(v) { return String(v || '').trim().toLowerCase() }
  function chatMatchesEntry(entry, chat) {
    const e = normalizeMatchKey(entry)
    if (!e || !chat) return false
    return e === normalizeMatchKey(chat.chat_id) || (!!chat.name && e === normalizeMatchKey(chat.name))
  }
  function isChatInList(list, chat) {
    return (list || []).some((entry) => chatMatchesEntry(entry, chat))
  }
  function removeChatFromList(list, chat) {
    return (list || []).filter((entry) => !chatMatchesEntry(entry, chat))
  }
  function addChatToList(list, chat) {
    const next = removeChatFromList(list, chat)
    if (chat?.chat_id) next.push(chat.chat_id)
    return next
  }

  function avatarColor(seed) {
    let h = 0
    for (const ch of String(seed || '')) h += ch.charCodeAt(0)
    return AVATAR_COLORS[h % AVATAR_COLORS.length]
  }

  function formatTime(ms) {
    if (!ms) return ''
    const d = new Date(ms)
    const now = new Date()
    const pad = (n) => String(n).padStart(2, '0')
    return d.toDateString() === now.toDateString()
      ? `${pad(d.getHours())}:${pad(d.getMinutes())}`
      : `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  }

  function formatDateLabel(ms) {
    if (!ms) return ''
    const d = new Date(ms)
    const now = new Date()
    if (d.toDateString() === now.toDateString()) return '今天'
    const yest = new Date(now)
    yest.setDate(now.getDate() - 1)
    if (d.toDateString() === yest.toDateString()) return '昨天'
    return `${d.getMonth() + 1}月${d.getDate()}日`
  }

  const SAFE_RICH_TAGS = new Set([
    'p', 'br', 'div', 'span', 'strong', 'b', 'em', 'i', 'u', 's', 'del',
    'code', 'pre', 'blockquote', 'ul', 'ol', 'li', 'hr',
    'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'a',
  ])
  const BLOCK_RICH_TAGS = new Set([
    'p', 'div', 'pre', 'blockquote', 'ul', 'ol', 'li', 'hr',
    'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'card',
  ])
  const STRIP_SUBTREE_TAGS = new Set([
    'script', 'style', 'iframe', 'object', 'embed', 'noscript', 'template',
    'svg', 'math', 'form', 'input', 'textarea', 'select', 'button',
    'meta', 'link', 'base', 'title', 'head',
  ])
  const INLINE_TOKEN_RE = /!\[([^\]]*)\]\(([^)\s]+)\)|\[([^\]]+)\]\(([^)\s]+)\)|\[(Image|File|Audio):\s*([^\]]+)\]|(https?:\/\/[^\s<>"'`]+)/gi

  function parseCardMarkup(text) {
    const raw = String(text || '').trim()
    const m = raw.match(/^<card\s+title="([^"]*)">([\s\S]*?)(?:<\/card>)?$/i)
    if (!m) return null
    return { title: m[1].trim(), body: m[2].trim() }
  }

  function parseFileMarkup(text) {
    const raw = String(text || '').trim()
    const m = raw.match(/^<file\b[^>]*name="([^"]+)"[^>]*\/?>$/i)
    return m ? m[1].trim() : null
  }

  function normalizeCustomSelfClosingTags(raw) {
    return String(raw ?? '').replace(/<(file|at)\b([^>]*?)\/>/gi, '<$1$2></$1>')
  }

  function sanitizeHref(rawHref) {
    const cleaned = String(rawHref || '').replace(/[\u0000-\u001F\u007F]+/g, '').trim()
    if (!cleaned || !/^(https?:|mailto:)/i.test(cleaned)) return ''
    try {
      const parsed = new URL(cleaned)
      if (parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'mailto:') {
        return parsed.href
      }
    } catch {
      return ''
    }
    return ''
  }

  function trimBareUrlTrailing(rawUrl) {
    let url = rawUrl
    let trailing = ''
    while (url.length > 0) {
      const last = url[url.length - 1]
      if (/[.,;:!?，。；：！？、》」】'"）\]}]/.test(last)) {
        if (last === ')') {
          const opens = (url.match(/\(/g) || []).length
          const closes = (url.match(/\)/g) || []).length
          if (opens >= closes) break
        }
        if (last === ']') {
          const opens = (url.match(/\[/g) || []).length
          const closes = (url.match(/\]/g) || []).length
          if (opens >= closes) break
        }
        trailing = last + trailing
        url = url.slice(0, -1)
      } else {
        break
      }
    }
    return { url, trailing }
  }

  function createSafeAnchor(href, label) {
    const anchor = document.createElement('a')
    anchor.href = href
    anchor.target = '_blank'
    anchor.rel = 'noopener noreferrer'
    anchor.textContent = label || href
    return anchor
  }

  function createMediaChip(label) {
    const chip = document.createElement('span')
    chip.className = 'im-media-chip'
    chip.textContent = label
    return chip
  }

  function createMentionChip(node) {
    const label = (
      node.textContent ||
      node.getAttribute('name') ||
      node.getAttribute('user_name') ||
      node.getAttribute('id') ||
      node.getAttribute('user_id') ||
      ''
    ).trim()
    const chip = document.createElement('span')
    chip.className = 'im-mention'
    chip.textContent = label ? (label.startsWith('@') ? label : `@${label}`) : '@成员'
    return chip
  }

  function createFileChip(node) {
    const name = (
      node.getAttribute('name') ||
      node.getAttribute('filename') ||
      node.textContent ||
      ''
    ).trim()
    return createMediaChip(name ? `文件 · ${name}` : '文件附件')
  }

  function createImageChip(alt) {
    const label = String(alt || '').trim()
    const clean = label && !/^img_/i.test(label) ? label : ''
    return createMediaChip(clean ? `图片 · ${clean}` : '图片消息')
  }

  function createAudioChip(detail) {
    const label = String(detail || '').trim()
    const chip = document.createElement('span')
    chip.className = 'im-media-chip im-audio-chip'
    chip.innerHTML = UI_ICONS.audio
    const text = document.createElement('span')
    const showDetail = label && !/^(voice|audio|file_)/i.test(label)
    text.textContent = showDetail ? `语音消息 · ${label}` : '语音消息'
    if (label) chip.title = label
    chip.appendChild(text)
    return chip
  }

  function appendRichTextTokens(target, text, inPre, inLink) {
    if (!text) return
    if (inPre) {
      target.appendChild(document.createTextNode(text))
      return
    }
    INLINE_TOKEN_RE.lastIndex = 0
    let lastIndex = 0
    let match
    while ((match = INLINE_TOKEN_RE.exec(text)) !== null) {
      if (match.index > lastIndex) {
        target.appendChild(document.createTextNode(text.slice(lastIndex, match.index)))
      }
      if (match[1] !== undefined) {
        target.appendChild(createImageChip(match[1]))
      } else if (match[3] !== undefined) {
        const label = match[3]
        const safeUrl = !inLink ? sanitizeHref(match[4]) : ''
        if (safeUrl) {
          target.appendChild(createSafeAnchor(safeUrl, label))
        } else {
          target.appendChild(document.createTextNode(inLink ? label : match[0]))
        }
      } else if (match[5] !== undefined) {
        const kind = match[5].toLowerCase()
        const detail = (match[6] || '').trim()
        if (kind === 'image') {
          target.appendChild(createImageChip(detail))
        } else if (kind === 'audio') {
          target.appendChild(createAudioChip(detail))
        } else {
          target.appendChild(createMediaChip(detail ? `文件 · ${detail}` : '文件附件'))
        }
      } else if (match[7] !== undefined) {
        if (inLink) {
          target.appendChild(document.createTextNode(match[7]))
        } else {
          const { url, trailing } = trimBareUrlTrailing(match[7])
          const safeUrl = sanitizeHref(url)
          if (safeUrl) {
            target.appendChild(createSafeAnchor(safeUrl, url))
            if (trailing) target.appendChild(document.createTextNode(trailing))
          } else {
            target.appendChild(document.createTextNode(match[7]))
          }
        }
      }
      lastIndex = INLINE_TOKEN_RE.lastIndex
    }
    if (lastIndex < text.length) {
      target.appendChild(document.createTextNode(text.slice(lastIndex)))
    }
  }

  function buildCardElement(title, bodyNodes) {
    const cardEl = document.createElement('div')
    cardEl.className = 'im-card-msg'
    const titleEl = document.createElement('div')
    titleEl.className = 'im-card-title'
    const badge = document.createElement('span')
    badge.className = 'im-card-badge'
    badge.textContent = '卡片'
    const titleText = document.createElement('span')
    titleText.textContent = title || '通知卡片'
    titleEl.appendChild(badge)
    titleEl.appendChild(titleText)
    cardEl.appendChild(titleEl)

    if (bodyNodes && bodyNodes.length > 0) {
      const bodyEl = document.createElement('div')
      bodyEl.className = 'im-card-body'
      appendSafeNodes(bodyEl, bodyNodes, false, false)
      if (bodyEl.childNodes.length > 0) cardEl.appendChild(bodyEl)
    }
    return cardEl
  }

  function appendSafeNodes(target, nodes, inPre, inLink = false) {
    const nodeList = Array.from(nodes || [])
    const hasBlockChild = !inPre && nodeList.some(
      (n) => n.nodeType === Node.ELEMENT_NODE && BLOCK_RICH_TAGS.has(n.tagName.toLowerCase())
    )
    for (const node of nodeList) {
      if (node.nodeType === Node.TEXT_NODE) {
        const val = node.nodeValue || ''
        if (hasBlockChild && !val.trim()) continue
        appendRichTextTokens(target, val, inPre, inLink)
        continue
      }
      if (node.nodeType !== Node.ELEMENT_NODE) continue
      const tag = node.tagName.toLowerCase()
      if (STRIP_SUBTREE_TAGS.has(tag)) continue

      if (tag === 'at') {
        target.appendChild(createMentionChip(node))
        continue
      }
      if (tag === 'file') {
        target.appendChild(createFileChip(node))
        continue
      }
      if (tag === 'img') {
        target.appendChild(createImageChip(node.getAttribute('alt') || node.getAttribute('title') || ''))
        continue
      }
      if (tag === 'card') {
        target.appendChild(buildCardElement((node.getAttribute('title') || '').trim(), node.childNodes))
        continue
      }

      if (!SAFE_RICH_TAGS.has(tag)) {
        appendSafeNodes(target, node.childNodes, inPre, inLink)
        continue
      }

      if (tag === 'br' || tag === 'hr') {
        target.appendChild(document.createElement(tag))
        continue
      }

      if (tag === 'a') {
        const safeUrl = sanitizeHref(node.getAttribute('href'))
        if (!safeUrl || inLink) {
          const fallback = document.createElement('span')
          appendSafeNodes(fallback, node.childNodes, inPre, inLink)
          if (fallback.childNodes.length > 0) target.appendChild(fallback)
          continue
        }
        const anchor = document.createElement('a')
        anchor.href = safeUrl
        anchor.target = '_blank'
        anchor.rel = 'noopener noreferrer'
        appendSafeNodes(anchor, node.childNodes, inPre, true)
        if (!anchor.childNodes.length) anchor.textContent = safeUrl
        target.appendChild(anchor)
        continue
      }

      const el = document.createElement(tag)
      appendSafeNodes(el, node.childNodes, inPre || tag === 'pre', inLink)
      target.appendChild(el)
    }
  }

  function renderSafeRichContent(container, raw) {
    container.textContent = ''
    const input = String(raw ?? '')
    if (!input) return
    const doc = new DOMParser().parseFromString(normalizeCustomSelfClosingTags(input), 'text/html')
    const frag = document.createDocumentFragment()
    appendSafeNodes(frag, doc.body ? doc.body.childNodes : [], false, false)
    container.appendChild(frag)
  }

  function extractPlainTextNodes(nodes, out) {
    for (const node of Array.from(nodes || [])) {
      if (node.nodeType === Node.TEXT_NODE) {
        const text = (node.nodeValue || '')
          .replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, (_, alt) => (alt && alt.trim() ? `[图片 ${alt.trim()}]` : '[图片]'))
          .replace(/\[([^\]]+)\]\((?:https?:\/\/|mailto:)[^)\s]+\)/gi, '$1')
          .replace(/\[Image:\s*[^\]]+\]/gi, '[图片]')
          .replace(/\[File:\s*([^\]]+)\]/gi, (_, name) => `[文件] ${name.trim()}`)
          .replace(/\[Audio:\s*[^\]]+\]/gi, '[语音]')
        if (text) out.push(text)
        continue
      }
      if (node.nodeType !== Node.ELEMENT_NODE) continue
      const tag = node.tagName.toLowerCase()
      if (STRIP_SUBTREE_TAGS.has(tag)) continue
      if (tag === 'at') {
        const label = (
          node.textContent ||
          node.getAttribute('name') ||
          node.getAttribute('user_name') ||
          node.getAttribute('id') ||
          node.getAttribute('user_id') ||
          ''
        ).trim()
        out.push(label ? (label.startsWith('@') ? label : `@${label}`) : '@成员')
        continue
      }
      if (tag === 'file') {
        const name = (node.getAttribute('name') || node.getAttribute('filename') || node.textContent || '').trim()
        out.push(name ? `[文件] ${name}` : '[文件]')
        continue
      }
      if (tag === 'img') {
        const alt = (node.getAttribute('alt') || node.getAttribute('title') || '').trim()
        out.push(alt ? `[图片 ${alt}]` : '[图片]')
        continue
      }
      if (tag === 'br' || tag === 'hr') {
        out.push(' ')
        continue
      }
      const isBlock = BLOCK_RICH_TAGS.has(tag)
      if (isBlock) out.push(' ')
      extractPlainTextNodes(node.childNodes, out)
      if (isBlock) out.push(' ')
    }
  }

  function stripRichToPlainText(raw) {
    const input = String(raw || '').trim()
    if (!input) return ''
    const doc = new DOMParser().parseFromString(normalizeCustomSelfClosingTags(input), 'text/html')
    const parts = []
    extractPlainTextNodes(doc.body ? doc.body.childNodes : [], parts)
    return parts.join('').replace(/\s+/g, ' ').trim()
  }

  function formatPreview(text) {
    const raw = String(text || '').trim()
    if (!raw) return '暂无消息'
    const card = parseCardMarkup(raw)
    if (card) {
      const cardSummary = card.title || stripRichToPlainText(card.body) || '通知卡片'
      return `[卡片] ${cardSummary}`
    }
    const fileName = parseFileMarkup(raw)
    if (fileName) return `[文件] ${fileName}`
    if (/^\[Image:\s*[^\]]+\]$/i.test(raw)) return '[图片]'
    if (/^\[File:\s*[^\]]+\]$/i.test(raw)) return '[文件]'
    if (/^\[Audio:\s*[^\]]+\]$/i.test(raw)) return '[语音]'
    const plain = stripRichToPlainText(raw)
    return plain || '暂无消息'
  }

  function renderRichBubble(bubble, text) {
    const raw = String(text || '').trim()
    const card = parseCardMarkup(raw)
    if (card) {
      bubble.textContent = ''
      const cardEl = document.createElement('div')
      cardEl.className = 'im-card-msg'
      const titleEl = document.createElement('div')
      titleEl.className = 'im-card-title'
      const badge = document.createElement('span')
      badge.className = 'im-card-badge'
      badge.textContent = '卡片'
      const titleText = document.createElement('span')
      titleText.textContent = card.title || '通知卡片'
      titleEl.appendChild(badge)
      titleEl.appendChild(titleText)
      cardEl.appendChild(titleEl)
      if (card.body) {
        const bodyEl = document.createElement('div')
        bodyEl.className = 'im-card-body'
        renderSafeRichContent(bodyEl, card.body)
        if (bodyEl.childNodes.length > 0) cardEl.appendChild(bodyEl)
      }
      bubble.appendChild(cardEl)
      return
    }
    renderSafeRichContent(bubble, text || '')
  }

  // Send Approval Policy Editor (Drawer Tab 1)
  function syncPolicyDraftFromAccount(preferredAccountId) {
    if (!state.accounts.length) {
      state.policyDraft = { accountId: '', sendPolicy: 'confirm', whitelist: [], requireConfirm: [] }
      return
    }
    const selectedChat = getSelectedChat()
    const targetId = preferredAccountId || state.policyDraft.accountId || selectedChat?.account_id || state.accounts[0].id
    const acc = state.accounts.find((a) => a.id === targetId) || state.accounts[0]
    state.policyDraft = {
      accountId: acc.id,
      sendPolicy: acc.send_policy || 'confirm',
      whitelist: [...(acc.whitelist || [])],
      requireConfirm: [...(acc.require_confirm || [])],
    }
  }

  function renderSendPolicyEditor() {
    const block = document.getElementById('sendPolicyBlock')
    const accSel = document.getElementById('policyAccountSelect')
    const policySel = document.getElementById('policyDefaultSelect')
    const listEl = document.getElementById('policyChatList')
    const metaEl = document.getElementById('policySummaryMeta')
    const hintEl = document.getElementById('policyHint')
    const saveBtn = document.getElementById('saveSendPolicyBtn')
    if (!block || !accSel || !policySel || !listEl) return

    if (!state.accounts.length) {
      accSel.innerHTML = '<option value="">暂无已连接账号</option>'
      accSel.disabled = true
      policySel.disabled = true
      saveBtn.disabled = true
      metaEl.textContent = ''
      hintEl.textContent = '请先前往「账号配置」绑定账号。'
      listEl.innerHTML = ''
      return
    }

    if (!state.accounts.some((a) => a.id === state.policyDraft.accountId)) {
      syncPolicyDraftFromAccount()
    }

    accSel.disabled = false
    policySel.disabled = false
    saveBtn.disabled = false
    accSel.innerHTML = state.accounts.map((a) =>
      `<option value="${esc(a.id)}">${esc(platformName(a.platform))} · ${esc(a.name)}</option>`
    ).join('')
    accSel.value = state.policyDraft.accountId
    policySel.value = state.policyDraft.sendPolicy

    const wlCount = state.policyDraft.whitelist.length
    const rcCount = state.policyDraft.requireConfirm.length
    metaEl.textContent = `免审批 ${wlCount} · 强制审批 ${rcCount}`

    if (state.policyDraft.sendPolicy === 'whitelist') {
      hintEl.textContent = '白名单内会话免审批直发，其余需确认；强制审批始终优先。'
    } else if (state.policyDraft.sendPolicy === 'draft') {
      hintEl.textContent = '默认仅保存草稿；命中「强制审批」的会话仍会进入待确认发信单。'
    } else {
      hintEl.textContent = '默认每次发信前确认；勾选「免审批直发」需将默认策略设为「白名单直发，其余确认」。'
    }

    const q = (document.getElementById('policyChatFilter')?.value || '').trim().toLowerCase()
    const chats = state.allChats.filter((c) => {
      if (c.account_id !== state.policyDraft.accountId) return false
      if (!q) return true
      return `${c.name || ''} ${c.chat_id || ''} ${chatTypeLabel(c.chat_type, c.platform)}`.toLowerCase().includes(q)
    })

    if (!chats.length) {
      listEl.innerHTML = '<div class="im-muted">暂无匹配的已同步会话，可点击右上角「同步」拉取私聊与群聊。</div>'
      return
    }

    listEl.innerHTML = ''
    chats.forEach((chat) => {
      const inWl = isChatInList(state.policyDraft.whitelist, chat)
      const inRc = isChatInList(state.policyDraft.requireConfirm, chat)
      const row = document.createElement('div')
      row.className = 'im-policy-chat-row'

      const head = document.createElement('div')
      head.className = 'im-policy-chat-head'
      const nameEl = document.createElement('span')
      nameEl.className = 'im-policy-chat-name'
      nameEl.textContent = chat.name || chat.chat_id
      const typePill = document.createElement('span')
      typePill.className = 'im-pill'
      typePill.textContent = chatTypeLabel(chat.chat_type, chat.platform)
      head.appendChild(nameEl)
      head.appendChild(typePill)

      const toggles = document.createElement('div')
      toggles.className = 'im-policy-chat-toggles'

      const wlBtn = document.createElement('button')
      wlBtn.type = 'button'
      wlBtn.className = 'im-toggle-chip' + (inWl ? ' active-ok' : '')
      wlBtn.setAttribute('aria-pressed', inWl ? 'true' : 'false')
      wlBtn.textContent = '免审批直发'
      wlBtn.onclick = () => {
        if (isChatInList(state.policyDraft.whitelist, chat)) {
          state.policyDraft.whitelist = removeChatFromList(state.policyDraft.whitelist, chat)
        } else {
          state.policyDraft.whitelist = addChatToList(state.policyDraft.whitelist, chat)
          state.policyDraft.requireConfirm = removeChatFromList(state.policyDraft.requireConfirm, chat)
        }
        renderSendPolicyEditor()
      }

      const rcBtn = document.createElement('button')
      rcBtn.type = 'button'
      rcBtn.className = 'im-toggle-chip' + (inRc ? ' active-warn' : '')
      rcBtn.setAttribute('aria-pressed', inRc ? 'true' : 'false')
      rcBtn.textContent = '强制审批'
      rcBtn.onclick = () => {
        if (isChatInList(state.policyDraft.requireConfirm, chat)) {
          state.policyDraft.requireConfirm = removeChatFromList(state.policyDraft.requireConfirm, chat)
        } else {
          state.policyDraft.requireConfirm = addChatToList(state.policyDraft.requireConfirm, chat)
          state.policyDraft.whitelist = removeChatFromList(state.policyDraft.whitelist, chat)
        }
        renderSendPolicyEditor()
      }

      toggles.appendChild(wlBtn)
      toggles.appendChild(rcBtn)
      row.appendChild(head)
      row.appendChild(toggles)
      listEl.appendChild(row)
    })
  }

  async function saveAccountApprovalRules(acc, sendPolicy, whitelist, requireConfirm) {
    const saved = await runCmd('im-bridge.accounts-save', {
      id: acc.id,
      platform: acc.platform,
      name: acc.name,
      send_policy: sendPolicy,
      whitelist: whitelist.join(','),
      require_confirm: requireConfirm.join(','),
    })
    if (saved?.id) {
      state.accounts = state.accounts.map((a) => (a.id === saved.id ? saved : a))
    }
    if (state.policyDraft.accountId === acc.id) {
      syncPolicyDraftFromAccount(acc.id)
    }
    renderSendPolicyEditor()
    renderActiveChatInfo()
    return saved
  }

  document.getElementById('policyAccountSelect').addEventListener('change', (e) => {
    syncPolicyDraftFromAccount(e.target.value)
    renderSendPolicyEditor()
  })
  document.getElementById('policyDefaultSelect').addEventListener('change', (e) => {
    state.policyDraft.sendPolicy = e.target.value
    renderSendPolicyEditor()
  })
  document.getElementById('policyChatFilter').addEventListener('input', renderSendPolicyEditor)
  document.getElementById('saveSendPolicyBtn').addEventListener('click', async () => {
    const acc = state.accounts.find((a) => a.id === state.policyDraft.accountId)
    if (!acc) return
    const btn = document.getElementById('saveSendPolicyBtn')
    btn.disabled = true
    try {
      await saveAccountApprovalRules(
        acc,
        state.policyDraft.sendPolicy,
        state.policyDraft.whitelist,
        state.policyDraft.requireConfirm,
      )
      await toast('success', '发信审批规则已保存')
    } catch (e) {
      await toast('error', String(e?.message || e))
    } finally {
      btn.disabled = false
    }
  })

  // Active Chat Info & Quick 3-Way Approval Switch (Drawer Tab 2)
  function getSelectedChat() {
    if (!state.selectedChatKey) return null
    return state.allChats.find((c) => `${c.account_id}:${c.chat_id}` === state.selectedChatKey) ||
      state.chats.find((c) => `${c.account_id}:${c.chat_id}` === state.selectedChatKey) ||
      null
  }

  function getChatApprovalMode(acc, chat) {
    if (!acc || !chat) return 'default'
    if (isChatInList(acc.require_confirm, chat)) return 'confirm'
    if (isChatInList(acc.whitelist, chat)) return 'whitelist'
    return 'default'
  }

  function renderActiveChatInfo() {
    const chat = getSelectedChat()
    const infoBody = document.getElementById('infoBody')
    const approvalBlock = document.getElementById('infoApprovalBlock')
    if (!infoBody || !approvalBlock) return
    if (!chat) {
      infoBody.innerHTML = '<div class="im-muted">请先从左侧选择一个会话。</div>'
      approvalBlock.hidden = true
      return
    }
    const acc = state.accounts.find((a) => a.id === chat.account_id)
    const accName = acc?.name || chat.account_id
    infoBody.innerHTML = `
      <div class="im-kv"><span>会话名称</span><strong>${esc(chat.name || chat.chat_id)}</strong></div>
      <div class="im-kv"><span>会话类型</span><strong>${esc(chatTypeLabel(chat.chat_type, chat.platform))}</strong></div>
      <div class="im-kv"><span>所属平台</span><strong>${esc(platformName(chat.platform))}</strong></div>
      <div class="im-kv"><span>连接账号</span><strong>${esc(accName)}</strong></div>
      <div class="im-kv"><span>账号默认策略</span><strong>${esc(policyLabel(acc?.send_policy || 'confirm'))}</strong></div>
      <div class="im-kv"><span>Chat ID</span><code>${esc(chat.chat_id)}</code></div>
    `
    if (!acc) {
      approvalBlock.hidden = true
      return
    }
    approvalBlock.hidden = false
    const mode = getChatApprovalMode(acc, chat)
    const badge = document.getElementById('infoApprovalBadge')
    const hint = document.getElementById('infoApprovalHint')
    if (mode === 'confirm') {
      badge.textContent = '强制审批'
      badge.className = 'im-pill warn'
      hint.textContent = 'Agent 向此会话发信时，始终需要你确认后才会发出。'
    } else if (mode === 'whitelist') {
      badge.textContent = '免审批直发'
      badge.className = acc.send_policy === 'whitelist' ? 'im-pill ok' : 'im-pill accent'
      hint.textContent = acc.send_policy === 'whitelist'
        ? 'Agent 向此会话发信将直接发出，无需二次确认。'
        : '已加入白名单；当前账号默认策略不是「白名单直发」，点击「免审批直发」将自动启用白名单直发。'
    } else {
      badge.textContent = '跟随默认'
      badge.className = 'im-pill'
      hint.textContent = `当前跟随账号默认策略：${policyLabel(acc.send_policy || 'confirm')}。`
    }

    approvalBlock.querySelectorAll('[data-chat-approval]').forEach((btn) => {
      const val = btn.dataset.chatApproval
      btn.classList.remove('active', 'active-ok', 'active-warn')
      if (val === mode) {
        btn.classList.add(val === 'whitelist' ? 'active-ok' : val === 'confirm' ? 'active-warn' : 'active')
      }
      btn.setAttribute('aria-pressed', val === mode ? 'true' : 'false')
    })
  }

  document.querySelectorAll('[data-chat-approval]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const chat = getSelectedChat()
      if (!chat) return
      const acc = state.accounts.find((a) => a.id === chat.account_id)
      if (!acc) return
      const targetMode = btn.dataset.chatApproval
      const buttons = document.querySelectorAll('[data-chat-approval]')
      buttons.forEach((b) => { b.disabled = true })
      try {
        let nextPolicy = acc.send_policy || 'confirm'
        let nextWl = [...(acc.whitelist || [])]
        let nextRc = [...(acc.require_confirm || [])]
        let toastMsg = '已恢复跟随账号默认策略'

        if (targetMode === 'default') {
          nextWl = removeChatFromList(nextWl, chat)
          nextRc = removeChatFromList(nextRc, chat)
        } else if (targetMode === 'whitelist') {
          nextWl = addChatToList(nextWl, chat)
          nextRc = removeChatFromList(nextRc, chat)
          if (nextPolicy !== 'whitelist') {
            nextPolicy = 'whitelist'
            toastMsg = '已设为免审批直发（账号策略已同步切换为白名单直发）'
          } else {
            toastMsg = '已设为免审批直发'
          }
        } else if (targetMode === 'confirm') {
          nextRc = addChatToList(nextRc, chat)
          nextWl = removeChatFromList(nextWl, chat)
          toastMsg = '已设为强制审批'
        }

        await saveAccountApprovalRules(acc, nextPolicy, nextWl, nextRc)
        await toast('success', toastMsg)
      } catch (e) {
        await toast('error', String(e?.message || e))
      } finally {
        buttons.forEach((b) => { b.disabled = false })
      }
    })
  })

  function openDrawer(tab) {
    const nextTab = tab === 'info' ? 'info' : 'rules'
    state.drawerTab = nextTab
    document.getElementById('contextDrawer').hidden = false
    document.querySelectorAll('.im-drawer-tabs button').forEach((b) => b.classList.toggle('active', b.dataset.ctx === nextTab))
    document.getElementById('ctx-rules').hidden = nextTab !== 'rules'
    document.getElementById('ctx-info').hidden = nextTab !== 'info'
    if (nextTab === 'rules') {
      syncPolicyDraftFromAccount()
      renderSendPolicyEditor()
      void loadRules()
    } else {
      renderActiveChatInfo()
    }
  }
  function closeDrawer() { document.getElementById('contextDrawer').hidden = true }

  document.getElementById('openAccountsBtn').addEventListener('click', openHostConfig)
  document.getElementById('openRulesBtn').addEventListener('click', () => openDrawer('rules'))
  document.getElementById('approvalsRulesBtn')?.addEventListener('click', () => openDrawer('rules'))
  document.querySelectorAll('#viewSwitch button[data-view]').forEach((btn) => {
    btn.addEventListener('click', () => setMainView(btn.dataset.view))
  })
  document.getElementById('closeDrawerBtn').addEventListener('click', closeDrawer)
  document.getElementById('threadInfoBtn').addEventListener('click', () => openDrawer('info'))
  document.querySelectorAll('.im-drawer-tabs button').forEach((b) => {
    b.addEventListener('click', () => openDrawer(b.dataset.ctx))
  })

  // Render Onboarding Cards (all navigate to unified host config page)
  function renderOnboarding() {
    const grid = document.getElementById('onboardCards')
    grid.innerHTML = ONBOARD_ITEMS.map((item) => `
      <div class="im-onboard-card">
        <span class="im-logo-tile">${LOGOS[item.id]}</span>
        <h3>${esc(item.name)}</h3>
        <p>${esc(item.desc)}</p>
        <button type="button" class="im-btn primary" data-ob="${item.id}">${esc(item.cta)}</button>
      </div>
    `).join('')
    grid.querySelectorAll('[data-ob]').forEach((btn) => {
      btn.addEventListener('click', openHostConfig)
    })
  }

  // Sync top button
  document.getElementById('syncBtn').addEventListener('click', async () => {
    const btn = document.getElementById('syncBtn')
    btn.disabled = true
    try {
      const res = await runCmd('im-bridge.sync', {})
      await toast('success', `同步完成，拉取 ${res?.pulled ?? res?.newItems ?? 0} 条新消息`)
      state.messagesByChat = {}
      await bootstrap(false)
    } catch (e) {
      await toast('error', String(e.message || e))
    } finally {
      btn.disabled = false
    }
  })

  function updateChatListMeta() {
    const unreadTotal = state.chats.reduce((sum, c) => sum + (c.unread_count || 0), 0)
    document.getElementById('unreadFilterBtn').textContent = unreadTotal > 0 ? `未读 (${unreadTotal})` : '未读'
    const chatMeta = document.getElementById('chatCountMeta')
    if (chatMeta) chatMeta.textContent = state.chats.length > 0 ? `${state.chats.length} 个会话` : ''
  }

  async function loadChats() {
    if (!state.accounts.length) { state.chats = []; return }
    try {
      const args = state.filterSource !== 'all' ? { account_id: state.filterSource } : {}
      const res = await runCmd('im-bridge.chat-list', args)
      state.chats = res?.items || []
      if (state.filterSource === 'all') state.allChats = state.chats
      updateChatListMeta()
      renderConvList()
      if (!state.selectedChatKey && state.chats.length > 0 && document.documentElement.dataset.size !== 'compact') {
        void selectChat(state.chats[0])
      }
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  function renderConvList() {
    const q = (document.getElementById('convSearch').value || '').trim().toLowerCase()
    const list = state.chats.filter((c) => {
      if (state.filterUnread === 'unread' && !(c.unread_count > 0)) return false
      if (q && !`${c.name} ${formatPreview(c.last_message?.text)}`.toLowerCase().includes(q)) return false
      return true
    })
    const el = document.getElementById('convList')
    if (!list.length) {
      el.innerHTML = '<div class="im-empty">暂无匹配的会话，可点击右上角「同步」拉取最新消息。</div>'
      return
    }
    el.innerHTML = ''
    list.forEach((c) => {
      const key = `${c.account_id}:${c.chat_id}`
      const title = c.name || c.chat_id
      const initial = Array.from(title)[0] || 'M'
      const cornerLogo = (LOGOS[c.platform] || LOGOS.feishu).replace(/width="20" height="20"/, 'width="11" height="11"')
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'im-conv-row' + (state.selectedChatKey === key ? ' active' : '')
      const lastOrigin = getOutboundOrigin(c.last_message)
      const originPrefix = !lastOrigin
        ? ''
        : lastOrigin.kind === 'agent'
          ? `<span class="im-conv-pre agent">${agentMarkHTML(c.last_message?.via_agent)}${esc(lastOrigin.agentName || 'Agent')} 代发：</span>`
          : '<span class="im-conv-pre">我：</span>'
      btn.innerHTML = `
        <span class="im-avatar-wrap">
          <span class="im-avatar" style="background:${avatarColor(title)}">${esc(initial)}</span>
          <span class="im-avatar-corner">${cornerLogo}</span>
        </span>
        <div class="im-conv-body">
          <div class="im-conv-r1">
            <strong>${esc(title)}</strong>
            <time>${esc(formatTime(c.last_message?.created_at_ms))}</time>
          </div>
          <div class="im-conv-r2">
            <span class="im-conv-sub">${originPrefix}${esc(formatPreview(c.last_message?.text))}</span>
            ${c.unread_count > 0 ? `<span class="im-unread-dot">${c.unread_count}</span>` : ''}
          </div>
        </div>
      `
      btn.onclick = () => void selectChat(c)
      el.appendChild(btn)
    })
  }

  function updateThreadChrome(chat) {
    const acc = state.accounts.find((a) => a.id === chat.account_id)
    const accName = acc?.name || chat.account_id
    document.getElementById('inboxSplit').classList.add('show-thread')
    document.getElementById('threadTitle').textContent = chat.name || chat.chat_id
    document.getElementById('threadMeta').textContent = `${platformName(chat.platform)} · ${accName} · ${chatTypeLabel(chat.chat_type, chat.platform)}`
    document.getElementById('composerSource').textContent = `以本人身份发送 · ${platformName(chat.platform)} · ${accName}`
    document.getElementById('composerBox').hidden = false
    document.getElementById('threadInfoBtn').hidden = false
    document.getElementById('ctxInfoTab').hidden = false
    renderActiveChatInfo()
  }

  async function selectChat(chat, forceReload = false) {
    const key = `${chat.account_id}:${chat.chat_id}`
    if (key !== state.selectedChatKey) {
      stopVoiceRecording(true)
    }
    state.selectedChatKey = key
    updateThreadChrome(chat)
    renderConvList()
    if (!forceReload && Array.isArray(state.messagesByChat[key])) {
      state.messages = state.messagesByChat[key]
      renderMessages()
      return
    }
    try {
      const res = await runCmd('im-bridge.message-list', { account_id: chat.account_id, chat_id: chat.chat_id, limit: '50' })
      state.messages = res?.items || []
      state.messagesByChat[key] = state.messages
      renderMessages()
    } catch (e) { await toast('error', String(e.message || e)) }
  }

  function renderMessages() {
    const el = document.getElementById('msgList')
    if (!state.messages.length) { el.innerHTML = '<div class="im-empty">暂无消息记录</div>'; return }
    el.innerHTML = ''
    // Own messages synced from the native client carry the real name; use it for every human row.
    const selfName = (state.messages.find((x) => x.direction === 'outbound' && x.sender_name && x.sender_name !== '我') || {}).sender_name || ''
    // Group first so the attribution footer can sit under the last bubble of each run.
    const items = []
    let lastDateKey = ''
    let lastSenderKey = ''
    let lastMsgMs = 0
    state.messages.forEach((m) => {
      const dateKey = m.created_at_ms ? new Date(m.created_at_ms).toDateString() : ''
      if (dateKey && dateKey !== lastDateKey) {
        lastDateKey = dateKey
        lastSenderKey = ''
        lastMsgMs = 0
        items.push({ sep: formatDateLabel(m.created_at_ms) })
      }
      const origin = getOutboundOrigin(m)
      const senderKey = origin
        ? `outbound:${origin.groupKey}`
        : `inbound:${m.sender_id || m.sender_name || ''}`
      const hasTime = m.created_at_ms > 0
      const timeGapExceeded = !hasTime || (lastMsgMs > 0 && Math.abs(m.created_at_ms - lastMsgMs) > 5 * 60 * 1000)
      items.push({ m, origin, grouped: senderKey === lastSenderKey && !timeGapExceeded })
      lastSenderKey = senderKey
      lastMsgMs = hasTime ? m.created_at_ms : 0
    })

    items.forEach((it, idx) => {
      if (it.sep !== undefined) {
        const sep = document.createElement('div')
        sep.className = 'im-date-sep'
        sep.textContent = it.sep
        el.appendChild(sep)
        return
      }
      const { m, origin, grouped } = it
      const next = items[idx + 1]
      const lastInGroup = !next || next.sep !== undefined || !next.grouped

      const row = document.createElement('div')
      row.className = `im-bubble-row ${m.direction}${origin ? ` origin-${origin.kind}` : ''}${grouped ? ' grouped' : ''}`
      if (origin) row.dataset.sendOrigin = origin.kind
      const avatar = grouped
        ? '<span class="im-av-spacer" aria-hidden="true"></span>'
        : !origin ? peerAvatarHTML(m.sender_name) : origin.kind === 'agent' ? agentAvatarHTML(m.via_agent) : selfAvatarHTML(selfName)
      const col = document.createElement('div')
      col.className = 'im-msg-col'
      if (!grouped) {
        const meta = document.createElement('div')
        meta.className = 'im-bubble-meta'
        const time = `<time>${esc(formatTime(m.created_at_ms))}</time>`
        if (!origin) {
          meta.innerHTML = `<span class="im-sender-name">${esc(m.sender_name || '对方')}</span>${time}`
        } else if (origin.kind === 'agent') {
          meta.innerHTML = `<b class="im-agent-name" title="${esc(origin.tooltip)}">${esc(origin.agentName || 'Agent')}</b><span>代发</span>${time}`
        } else {
          meta.innerHTML = time
        }
        col.appendChild(meta)
      }
      const bubble = document.createElement('div')
      bubble.className = 'im-bubble'
      renderRichBubble(bubble, m.text)
      col.appendChild(bubble)
      if (origin?.kind === 'agent' && lastInGroup && (origin.session || origin.approved)) {
        const foot = document.createElement('div')
        foot.className = 'im-bubble-foot'
        const parts = []
        if (origin.session) parts.push(sessionChipHTML(origin.session))
        if (origin.approved) parts.push(approvedHTML('你已审批'))
        foot.innerHTML = parts.join('<span class="im-dot" aria-hidden="true">·</span>')
        col.appendChild(foot)
      }
      if (origin) {
        row.appendChild(col)
        row.insertAdjacentHTML('beforeend', avatar)
      } else {
        row.insertAdjacentHTML('beforeend', avatar)
        row.appendChild(col)
      }
      el.appendChild(row)
    })
    el.scrollTop = el.scrollHeight
  }

  async function loadPending() {
    try {
      const res = await runCmd('im-bridge.pending-list', {})
      applyPendingItems(res?.items || [])
    } catch {
      applyPendingItems([])
    }
  }

  // Filters & Composer
  document.querySelectorAll('[data-unread]').forEach((b) => {
    b.addEventListener('click', () => {
      state.filterUnread = b.dataset.unread
      document.querySelectorAll('[data-unread]').forEach((x) => x.classList.toggle('active', x === b))
      renderConvList()
    })
  })
  document.getElementById('sourceFilter').addEventListener('change', (e) => {
    state.filterSource = e.target.value
    void loadChats()
  })
  document.getElementById('convSearch').addEventListener('input', renderConvList)
  document.getElementById('mobileBackBtn').addEventListener('click', () => document.getElementById('inboxSplit').classList.remove('show-thread'))

  const MAX_MEDIA_BYTES = 15 * 1024 * 1024
  let mediaRecorder = null
  let recordStream = null
  let recordChunks = []
  let recordInterval = null
  let recordStartMs = 0

  function formatFileSize(bytes) {
    if (!Number.isFinite(bytes) || bytes <= 0) return ''
    if (bytes < 1024) return `${bytes} B`
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  }

  function formatDuration(sec) {
    const total = Math.max(0, Math.floor(sec || 0))
    const mm = String(Math.floor(total / 60)).padStart(2, '0')
    const ss = String(total % 60).padStart(2, '0')
    return `${mm}:${ss}`
  }

  function readBlobAsBase64(blob) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => {
        const res = String(reader.result || '')
        const idx = res.indexOf(';base64,')
        resolve(idx >= 0 ? res.slice(idx + 8) : res)
      }
      reader.onerror = () => reject(new Error('读取文件失败'))
      reader.readAsDataURL(blob)
    })
  }

  function clearPendingAttachment() {
    if (state.pendingAttachment?.previewUrl) {
      try { URL.revokeObjectURL(state.pendingAttachment.previewUrl) } catch {}
    }
    state.pendingAttachment = null
    renderAttachPreview()
  }

  function renderAttachPreview() {
    const bar = document.getElementById('attachPreviewBar')
    if (!bar) return
    const att = state.pendingAttachment
    if (!att) {
      bar.hidden = true
      bar.innerHTML = ''
      return
    }
    bar.hidden = false
    bar.innerHTML = ''

    const item = document.createElement('div')
    item.className = 'im-attach-chip' + (att.kind === 'image' ? ' is-image' : '')

    if (att.kind === 'image' && att.previewUrl) {
      const thumb = document.createElement('img')
      thumb.className = 'im-attach-thumb'
      thumb.src = att.previewUrl
      thumb.alt = att.name
      item.appendChild(thumb)
    } else {
      const ic = document.createElement('span')
      ic.className = 'im-attach-ic'
      ic.innerHTML = mediaKindIconHTML(att.kind)
      item.appendChild(ic)
    }

    const meta = document.createElement('div')
    meta.className = 'im-attach-meta'
    const nameEl = document.createElement('span')
    nameEl.className = 'im-attach-name'
    nameEl.textContent = att.name
    const subParts = [mediaKindLabel(att.kind)]
    if (att.durationSec) subParts.push(formatDuration(att.durationSec))
    if (att.size) subParts.push(formatFileSize(att.size))
    const subEl = document.createElement('span')
    subEl.className = 'im-attach-sub'
    subEl.textContent = subParts.join(' · ')
    meta.appendChild(nameEl)
    meta.appendChild(subEl)
    item.appendChild(meta)

    const rm = document.createElement('button')
    rm.type = 'button'
    rm.className = 'im-icon-btn im-attach-remove'
    rm.setAttribute('aria-label', '移除附件')
    rm.title = '移除附件'
    rm.innerHTML = UI_ICONS.close
    rm.onclick = clearPendingAttachment
    item.appendChild(rm)

    bar.appendChild(item)
  }

  async function stageSelectedBlob(kind, blob, explicitName, durationSec = 0) {
    if (!blob) return
    if (blob.size <= 0) {
      await toast('warning', '所选文件内容为空')
      return
    }
    if (blob.size > MAX_MEDIA_BYTES) {
      await toast('error', '附件大小超过 15MB 上限，请压缩后再发')
      return
    }
    try {
      const dataBase64 = await readBlobAsBase64(blob)
      const fallbackName = kind === 'image' ? 'image.png' : (kind === 'audio' ? 'voice.webm' : 'file.bin')
      const name = String(explicitName || blob.name || fallbackName).trim() || fallbackName
      clearPendingAttachment()
      const previewUrl = kind === 'image' ? URL.createObjectURL(blob) : ''
      state.pendingAttachment = { kind, name, size: blob.size, dataBase64, previewUrl, durationSec }
      renderAttachPreview()
    } catch (err) {
      await toast('error', String(err?.message || err || '读取附件失败'))
    }
  }

  function setRecordingUI(active) {
    const btn = document.getElementById('recordAudioBtn')
    const timer = document.getElementById('recordTimer')
    const timerText = document.getElementById('recordTimerText')
    if (btn) {
      btn.classList.toggle('recording', active)
      btn.setAttribute('aria-label', active ? '停止录音' : '录制语音')
      btn.title = active ? '点击停止录音' : '录制或选择语音'
      btn.innerHTML = active
        ? '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="6" y="6" width="12" height="12" rx="2"/></svg>'
        : '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><line x1="12" y1="19" x2="12" y2="22"/></svg>'
    }
    if (timer) timer.hidden = !active
    if (timerText && !active) timerText.textContent = '00:00'
  }

  function cleanupRecorderTracks() {
    if (recordInterval) {
      clearInterval(recordInterval)
      recordInterval = null
    }
    if (recordStream) {
      recordStream.getTracks().forEach((t) => { try { t.stop() } catch {} })
      recordStream = null
    }
    mediaRecorder = null
    setRecordingUI(false)
  }

  function stopVoiceRecording(discard = false) {
    if (!mediaRecorder || mediaRecorder.state === 'inactive') {
      cleanupRecorderTracks()
      return
    }
    if (discard) {
      mediaRecorder.onstop = null
      try { mediaRecorder.stop() } catch {}
      cleanupRecorderTracks()
      return
    }
    try { mediaRecorder.stop() } catch { cleanupRecorderTracks() }
  }

  async function toggleVoiceRecording() {
    if (mediaRecorder && mediaRecorder.state !== 'inactive') {
      stopVoiceRecording(false)
      return
    }
    const audioInput = document.getElementById('audioFileInput')
    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === 'undefined') {
      if (audioInput) audioInput.click()
      return
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
      const preferred = ['audio/ogg;codecs=opus', 'audio/webm;codecs=opus', 'audio/webm', 'audio/mp4']
      const mimeType = preferred.find((m) => typeof MediaRecorder.isTypeSupported === 'function' && MediaRecorder.isTypeSupported(m)) || ''
      const rec = mimeType ? new MediaRecorder(stream, { mimeType }) : new MediaRecorder(stream)
      recordStream = stream
      mediaRecorder = rec
      recordChunks = []
      recordStartMs = Date.now()

      rec.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) recordChunks.push(ev.data)
      }
      rec.onerror = () => {
        cleanupRecorderTracks()
        void toast('error', '录音中断，请重试或选择音频文件')
      }
      rec.onstop = () => {
        const elapsedSec = Math.max(1, Math.round((Date.now() - recordStartMs) / 1000))
        const finalType = rec.mimeType || mimeType || 'audio/webm'
        const chunks = recordChunks
        recordChunks = []
        cleanupRecorderTracks()
        if (!chunks.length) return
        const blob = new Blob(chunks, { type: finalType })
        const ext = finalType.includes('ogg') ? 'ogg' : (finalType.includes('mp4') ? 'm4a' : 'webm')
        const d = new Date()
        const pad = (n) => String(n).padStart(2, '0')
        const fname = `voice-${pad(d.getHours())}${pad(d.getMinutes())}${pad(d.getSeconds())}.${ext}`
        void stageSelectedBlob('audio', blob, fname, elapsedSec)
      }

      rec.start(250)
      setRecordingUI(true)
      const timerText = document.getElementById('recordTimerText')
      if (timerText) timerText.textContent = '00:00'
      recordInterval = setInterval(() => {
        const sec = Math.floor((Date.now() - recordStartMs) / 1000)
        if (timerText) timerText.textContent = formatDuration(sec)
        if (sec >= 120) stopVoiceRecording(false)
      }, 250)
    } catch {
      cleanupRecorderTracks()
      await toast('info', '未获取到麦克风权限，已切换为选择音频文件')
      if (audioInput) audioInput.click()
    }
  }

  document.getElementById('pickImageBtn')?.addEventListener('click', () => {
    const input = document.getElementById('imageFileInput')
    if (input) { input.value = ''; input.click() }
  })
  document.getElementById('pickFileBtn')?.addEventListener('click', () => {
    const input = document.getElementById('genericFileInput')
    if (input) { input.value = ''; input.click() }
  })
  document.getElementById('recordAudioBtn')?.addEventListener('click', () => void toggleVoiceRecording())

  document.getElementById('imageFileInput')?.addEventListener('change', (e) => {
    const f = e.target.files?.[0]
    if (f) void stageSelectedBlob('image', f, f.name)
    e.target.value = ''
  })
  document.getElementById('genericFileInput')?.addEventListener('change', (e) => {
    const f = e.target.files?.[0]
    if (f) void stageSelectedBlob('file', f, f.name)
    e.target.value = ''
  })
  document.getElementById('audioFileInput')?.addEventListener('change', (e) => {
    const f = e.target.files?.[0]
    if (f) void stageSelectedBlob('audio', f, f.name)
    e.target.value = ''
  })

  async function handleSend() {
    if (state.sending || !state.selectedChatKey) return
    if (mediaRecorder && mediaRecorder.state !== 'inactive') {
      await toast('warning', '请先点击停止录音后再发送')
      return
    }
    const input = document.getElementById('composerInput')
    const sendBtn = document.getElementById('sendBtn')
    const text = input.value.trim()
    const att = state.pendingAttachment
    if (!text && !att) return

    const [accountId, chatId] = state.selectedChatKey.split(':')
    const activeChat = getSelectedChat()
    const args = { account_id: accountId, chat_id: chatId }
    if (activeChat?.name) args.chat_name = activeChat.name
    if (text) args.text = text
    if (att) {
      args.media_kind = att.kind
      args.media_name = att.name
      args.media_data_base64 = att.dataBase64
    }

    state.sending = true
    if (sendBtn) {
      sendBtn.disabled = true
      sendBtn.textContent = att ? '上传发送中…' : '发送中…'
    }
    try {
      const receipt = await runCmd('im-bridge.ui-send', args, { timeoutMs: att ? 90000 : 30000 })
      input.value = ''
      input.style.height = 'auto'
      clearPendingAttachment()
      if (state.missingSendScope && state.missingSendScope.accountId === accountId) {
        clearScopePoll()
        state.missingSendScope = null
        renderPendingBanner()
      }
      optimisticallyAppendSentMessage(
        {
          account_id: accountId,
          chat_id: chatId,
          chat_name: activeChat?.name || chatId,
          platform: activeChat?.platform || receipt?.platform || 'feishu',
          media_kind: att?.kind || '',
          media_name: att?.name || '',
        },
        text,
        receipt,
      )
      await toast('success', receipt?.message_id ? `已发送 (${receipt.message_id})` : '已发送')
      state.messagesByChat = {}
      await bootstrap(false)
    } catch (e) {
      if (isMissingScopeError(e)) {
        await handleMissingSendScope(accountId)
      } else {
        await toast('error', String(e.message || e))
      }
    } finally {
      state.sending = false
      if (sendBtn) {
        sendBtn.disabled = false
        sendBtn.textContent = '发送'
      }
    }
  }
  document.getElementById('sendBtn').addEventListener('click', () => void handleSend())
  const composerEl = document.getElementById('composerInput')
  composerEl.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void handleSend() }
  })
  composerEl.addEventListener('paste', (e) => {
    const items = Array.from(e.clipboardData?.items || [])
    const imgItem = items.find((it) => it.kind === 'file' && String(it.type || '').startsWith('image/'))
    if (!imgItem) return
    const file = imgItem.getAsFile()
    if (!file) return
    e.preventDefault()
    const ext = (file.type.split('/')[1] || 'png').replace(/[^a-z0-9]/gi, '') || 'png'
    const name = file.name && file.name !== 'image.png' ? file.name : `pasted-${Date.now()}.${ext}`
    void stageSelectedBlob('image', file, name)
  })
  composerEl.addEventListener('input', () => {
    composerEl.style.height = 'auto'
    composerEl.style.height = Math.min(composerEl.scrollHeight, 140) + 'px'
  })

  // Resizable conversation rail splitter (safe in sandboxed iframes without allow-same-origin)
  ;(() => {
    const resizer = document.getElementById('railResizer')
    if (!resizer) return
    const safeGetW = () => { try { return Number(window.localStorage.getItem('roami.im.railWidth') || 0) } catch { return 0 } }
    const safeSetW = (v) => { try { window.localStorage.setItem('roami.im.railWidth', String(v)) } catch {} }
    const savedW = safeGetW()
    if (savedW >= 260 && savedW <= 440) {
      document.documentElement.style.setProperty('--rail-w', `${savedW}px`)
    }
    resizer.addEventListener('pointerdown', (ev) => {
      ev.preventDefault()
      resizer.classList.add('dragging')
      resizer.setPointerCapture(ev.pointerId)
      const onMove = (e) => {
        const w = Math.max(260, Math.min(440, Math.round(e.clientX)))
        document.documentElement.style.setProperty('--rail-w', `${w}px`)
      }
      const onUp = (e) => {
        resizer.classList.remove('dragging')
        resizer.releasePointerCapture(e.pointerId)
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        const finalW = Math.max(260, Math.min(440, Math.round(e.clientX)))
        safeSetW(finalW)
      }
      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
    })
  })()

  // Rules & Digest
  document.querySelectorAll('[data-rview]').forEach((b) => {
    b.addEventListener('click', () => {
      state.ruleView = b.dataset.rview
      document.querySelectorAll('[data-rview]').forEach((x) => x.classList.toggle('active', x === b))
      document.getElementById('ruleVisualView').hidden = state.ruleView !== 'visual'
      document.getElementById('ruleCodeView').hidden = state.ruleView !== 'code'
    })
  })

  function renderRuleVisual(code) {
    const lines = (code || '').split('\n')
    const blocks = []
    let comment = ''
    for (const raw of lines) {
      const line = raw.trim()
      if (line.startsWith('#') && !line.startsWith('#!')) comment = line.replace(/^#+\s*/, '')
      else if (line.includes('action') && /(notify|draft_reply|digest|spawn_task|auto_reply)/.test(line)) {
        const m = line.match(/(notify|draft_reply|digest|spawn_task|auto_reply)/)
        blocks.push({ title: comment || `动作：${m[1]}`, action: m[1], snippet: line })
        comment = ''
      }
    }
    document.getElementById('ruleVisualView').innerHTML = blocks.length
      ? blocks.map((b) => `<div class="im-rule-card"><div class="im-block-head"><strong>${esc(b.title)}</strong><span class="im-pill accent">${esc(b.action)}</span></div><code>${esc(b.snippet)}</code></div>`).join('')
      : '<div class="im-muted">可切换「源码」查看 rules.py，或在首页直接对个人智能体说「帮我调整消息规则」。</div>'
  }

  async function loadRules() {
    try {
      const res = await runCmd('im-bridge.rule-get', {})
      const code = res.draft?.code || res.active?.code || ''
      document.getElementById('ruleVerPill').textContent = `v${res.active_version}`
      document.getElementById('ruleCodeInput').value = code
      renderRuleVisual(code)
      if (res.pipeline) {
        document.getElementById('pipeEnabled').checked = !!res.pipeline.enabled
        document.getElementById('pipeMaxAction').value = res.pipeline.max_action || 'draft_reply'
        document.getElementById('pipeQuiet').value = res.pipeline.quiet_hours || ''
        document.getElementById('pipeMaxWakes').value = res.pipeline.max_wakes_per_hour ? String(res.pipeline.max_wakes_per_hour) : '12'
      }
      const dcfg = await runCmd('im-bridge.digest-config', {})
      if (dcfg) {
        document.getElementById('digestEnabled').checked = !!dcfg.enabled
        document.getElementById('digestTime').value = dcfg.daily_at || '18:00'
        document.getElementById('digestScope').value = dcfg.scope || 'all'
      }
    } catch (e) { await toast('error', String(e.message || e)) }
  }

  document.getElementById('saveDigestBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.digest-config', {
        enabled: document.getElementById('digestEnabled').checked ? 'true' : 'false',
        daily_at: document.getElementById('digestTime').value.trim(),
        scope: document.getElementById('digestScope').value,
      })
      await toast('success', '每日总结配置已保存')
    } catch (e) { await toast('error', String(e.message || e)) }
  })
  document.getElementById('runDigestNowBtn').addEventListener('click', async () => {
    const out = document.getElementById('digestPreviewOut')
    try {
      const res = await runCmd('im-bridge.digest-push', { hours: '24', scope: document.getElementById('digestScope').value })
      const d = res?.digest || {}
      out.hidden = false
      out.textContent = `已生成今日摘要：${d.total_messages || 0} 条消息（未读 ${d.total_unread || 0} 条，${d.chat_count || 0} 个会话）` + (res?.pushed ? '\n已推送至首页个人智能体。' : '')
      await toast('success', '已生成今日消息总结')
    } catch (e) { await toast('error', String(e.message || e)) }
  })
  document.getElementById('savePipeBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.inbound-config', {
        enabled: document.getElementById('pipeEnabled').checked ? 'true' : 'false',
        max_action: document.getElementById('pipeMaxAction').value,
        quiet_hours: document.getElementById('pipeQuiet').value.trim(),
        max_wakes_per_hour: document.getElementById('pipeMaxWakes').value.trim() || '12',
      })
      await toast('success', '通路配置已保存')
    } catch (e) { await toast('error', String(e.message || e)) }
  })
  document.getElementById('previewRuleBtn').addEventListener('click', async () => {
    const out = document.getElementById('rulePreviewOut')
    try {
      await runCmd('im-bridge.rule-draft', { code: document.getElementById('ruleCodeInput').value, summary: '工作区回放预览' })
      const preview = await runCmd('im-bridge.rule-preview', { hours: '24' })
      out.hidden = false
      out.textContent = `近 ${preview.window_hours}h 扫描 ${preview.scanned_count} 条，命中 ${preview.matched_count} 条\n` +
        ((preview.hits || []).map((h) => `- [${platformName(h.platform)}] ${h.sender}: ${h.text} -> ${h.action}`).join('\n') || '（无命中记录）')
    } catch (e) { out.hidden = false; out.textContent = `校验失败：${e.message || e}` }
  })
  document.getElementById('publishRuleBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.rule-draft', { code: document.getElementById('ruleCodeInput').value, summary: '工作区手动发布' })
      const pub = await runCmd('im-bridge.rule-publish', {})
      await toast('success', `规则脚本 v${pub.active_version} 已发布生效`)
      await loadRules()
    } catch (e) { await toast('error', String(e.message || e)) }
  })
  document.getElementById('rollbackRuleBtn').addEventListener('click', async () => {
    try {
      const res = await runCmd('im-bridge.rule-rollback', {})
      await toast('success', `已回滚至 v${res.active_version}`)
      await loadRules()
    } catch (e) { await toast('error', String(e.message || e)) }
  })

  function applyAccountsState(accounts) {
    state.accounts = accounts || []
    const count = state.accounts.length
    const pill = document.getElementById('accStatusPill')
    pill.textContent = count > 0 ? `${count} 个账号已连接` : '未连接账号'
    pill.className = count > 0 ? 'im-pill ok' : 'im-pill'
    syncMainViewVisibility()
    const sel = document.getElementById('sourceFilter')
    const prev = sel.value
    sel.innerHTML = '<option value="all">全部来源</option>' + state.accounts.map((a) =>
      `<option value="${esc(a.id)}">${esc(platformName(a.platform))} · ${esc(a.name)}</option>`
    ).join('')
    if ([...sel.options].some((o) => o.value === prev)) sel.value = prev
    else state.filterSource = 'all'
  }

  function applyPendingItems(items) {
    state.pendingItems = items || []
    const validIds = new Set(state.pendingItems.map((p) => p.confirm_id))
    for (const key of Object.keys(state.approvalDrafts)) {
      if (!validIds.has(key)) delete state.approvalDrafts[key]
    }
    renderApprovalsView()
    renderPendingBanner()
  }

  const SYNC_STALE_MS = 2 * 60 * 1000
  let bgSyncInFlight = false

  function isSyncStale(lastSyncAt) {
    if (!lastSyncAt) return true
    const ts = Date.parse(lastSyncAt)
    if (!Number.isFinite(ts)) return true
    return Date.now() - ts > SYNC_STALE_MS
  }

  async function applyBootstrapPayload(data) {
    applyAccountsState(data?.accounts || [])
    state.allChats = data?.chats || []
    state.chats = state.filterSource !== 'all'
      ? state.allChats.filter((c) => c.account_id === state.filterSource)
      : state.allChats
    state.messagesByChat = data?.messages_by_chat || {}
    updateChatListMeta()
    applyPendingItems(data?.pending || [])

    const drawerOpen = !document.getElementById('contextDrawer').hidden
    if (drawerOpen && state.drawerTab === 'rules') {
      syncPolicyDraftFromAccount()
      renderSendPolicyEditor()
    }

    const activeChat = getSelectedChat()
    if (activeChat) {
      const key = `${activeChat.account_id}:${activeChat.chat_id}`
      updateThreadChrome(activeChat)
      renderConvList()
      if (Array.isArray(state.messagesByChat[key])) {
        state.messages = state.messagesByChat[key]
        renderMessages()
      } else {
        await selectChat(activeChat, true)
      }
      return
    }

    if (state.chats.length > 0 && document.documentElement.dataset.size !== 'compact') {
      const first = state.chats[0]
      const key = `${first.account_id}:${first.chat_id}`
      state.selectedChatKey = key
      updateThreadChrome(first)
      state.messages = Array.isArray(state.messagesByChat[key]) ? state.messagesByChat[key] : (data?.first_messages || [])
      renderConvList()
      renderMessages()
      return
    }

    renderConvList()
  }

  async function silentBackgroundSync() {
    if (bgSyncInFlight) return
    bgSyncInFlight = true
    try {
      const res = await runCmd('im-bridge.sync', {}, { timeoutMs: 90000 })
      const pulled = Number(res?.pulled ?? res?.newItems ?? 0)
      if (pulled > 0) {
        state.messagesByChat = {}
        const data = await runCmd('im-bridge.bootstrap', {}, { cacheable: false })
        await applyBootstrapPayload(data)
      }
    } catch {
      // Background sync stays silent so first-screen UX is never interrupted.
    } finally {
      bgSyncInFlight = false
    }
  }

  async function bootstrap(allowCache = true) {
    bootstrapped = true
    const pill = document.getElementById('accStatusPill')
    const errBox = document.getElementById('loadErrorView')
    if (errBox) errBox.hidden = true
    try {
      const data = await runCmd('im-bridge.bootstrap', {}, { cacheable: allowCache })
      await applyBootstrapPayload(data)
      if (allowCache && state.accounts.some((a) => a.connected) && isSyncStale(data?.last_sync_at)) {
        void silentBackgroundSync()
      }
    } catch (e) {
      if (pill) { pill.textContent = '加载失败'; pill.className = 'im-pill warn' }
      if (errBox) {
        const msgEl = document.getElementById('loadErrorMsg')
        if (msgEl) msgEl.textContent = String(e?.message || e || '加载工作区失败')
        errBox.hidden = false
      }
      await toast('error', String(e?.message || e))
    }
  }
  document.getElementById('retryLoadBtn')?.addEventListener('click', () => {
    const pill = document.getElementById('accStatusPill')
    if (pill) { pill.textContent = '加载中'; pill.className = 'im-pill' }
    void bootstrap()
  })

  renderOnboarding()
  window.parent.postMessage({ source: 'roami-plugin', type: 'plugin:ready' }, '*')
  setTimeout(() => { if (!bootstrapped) void bootstrap() }, 250)
})()
