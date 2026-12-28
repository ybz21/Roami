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
  const ONBOARD_ITEMS = [
    { id: 'feishu', name: '飞书 (Feishu)', desc: '两步向导配置多公司飞书账号，支持同事消歧与机器人管家。', cta: '配置飞书' },
    { id: 'dingtalk', name: '钉钉 (DingTalk)', desc: '多组织 OAuth 接入，支持私聊/群聊收发与告警联动。', cta: '配置钉钉' },
    { id: 'email', name: '邮箱 (IMAP / SMTP)', desc: '内置 Gmail、腾讯/阿里/网易企业邮预设，多账号实时收发。', cta: '配置邮箱' },
    { id: 'slack', name: 'Slack', desc: '多工作区频道与私聊同步，支持团队消息回复与每日汇总。', cta: '配置 Slack' },
  ]
  const EMAIL_PRESETS = {
    gmail: { imap: 'imap.gmail.com', imapPort: '993', smtp: 'smtp.gmail.com', smtpPort: '465' },
    exmail: { imap: 'imap.exmail.qq.com', imapPort: '993', smtp: 'smtp.exmail.qq.com', smtpPort: '465' },
    alimail: { imap: 'imap.qiye.aliyun.com', imapPort: '993', smtp: 'smtp.qiye.aliyun.com', smtpPort: '465' },
    '163': { imap: 'imap.163.com', imapPort: '993', smtp: 'smtp.163.com', smtpPort: '465' },
  }
  const AVATAR_COLORS = ['#6284da', '#57a99c', '#b384c3', '#db9b61', '#788ba5']

  const state = {
    accounts: [],
    chats: [],
    filterUnread: 'all',
    filterSource: 'all',
    selectedChatKey: '',
    messages: [],
    messagesByChat: {},
    pendingItems: [],
    missingSendScope: null,
    drawerTab: 'accounts',
    ruleView: 'visual',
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
      if (job?.authorization_url) {
        state.missingSendScope.authUrl = job.authorization_url
        state.missingSendScope.statusMsg = job.message || '请打开授权链接完成飞书发信授权，完成后自动生效'
        renderPendingBanner()
        let attempts = 0
        scopePollTimer = setInterval(async () => {
          attempts += 1
          if (attempts > 60 || !state.missingSendScope || state.missingSendScope.accountId !== accountId) {
            clearScopePoll()
            return
          }
          try {
            const st = await runCmd('im-bridge.oauth-status', { account_id: accountId })
            if (st?.state === 'completed') {
              clearScopePoll()
              state.missingSendScope = null
              renderPendingBanner()
              await toast('success', '本人发信权限已补齐，可重新发送消息')
            } else if (st?.state === 'failed') {
              clearScopePoll()
              if (state.missingSendScope) {
                state.missingSendScope.statusMsg = st.message || '授权未完成，请重试'
                renderPendingBanner()
              }
            }
          } catch {}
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

  function renderPendingBanner() {
    const banner = document.getElementById('pendingBanner')
    const items = state.pendingItems || []
    const scopeNotice = state.missingSendScope
    if (!items.length && !scopeNotice) {
      banner.hidden = true
      banner.innerHTML = ''
      return
    }
    banner.hidden = false
    banner.innerHTML = ''

    if (scopeNotice) {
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

    items.forEach((item) => {
      const row = document.createElement('div')
      row.className = 'im-confirm-item'
      row.innerHTML = `<div><span class="im-pill warn">Agent 待确认发信</span> <strong>${esc(platformName(item.platform))} → ${esc(item.chat_name || item.chat_id)}</strong>：${esc(item.text)}</div>`
      const ops = document.createElement('div')
      ops.className = 'im-actions'
      const okBtn = document.createElement('button')
      okBtn.type = 'button'; okBtn.className = 'im-btn primary'; okBtn.textContent = '确认发送'
      okBtn.onclick = async () => {
        try {
          const rec = await runCmd('im-bridge.confirm-send', { confirm_id: item.confirm_id, confirm_token: item.confirm_token })
          if (state.missingSendScope && state.missingSendScope.accountId === item.account_id) {
            clearScopePoll()
            state.missingSendScope = null
          }
          await toast('success', rec?.message_id ? `已发送 (${rec.message_id})` : '已发送')
          await loadPending(); await loadChats()
        } catch (err) {
          if (isMissingScopeError(err)) {
            await handleMissingSendScope(item.account_id)
          } else {
            await toast('error', String(err.message || err))
          }
        }
      }
      const cancelBtn = document.createElement('button')
      cancelBtn.type = 'button'; cancelBtn.className = 'im-btn ghost'; cancelBtn.textContent = '取消'
      cancelBtn.onclick = async () => { await runCmd('im-bridge.pending-cancel', { confirm_id: item.confirm_id }); await loadPending() }
      ops.appendChild(okBtn); ops.appendChild(cancelBtn)
      row.appendChild(ops); banner.appendChild(row)
    })
  }

  const platformName = (p) => ({ feishu: '飞书', dingtalk: '钉钉', email: '邮箱', slack: 'Slack', github: 'GitHub' }[p] || p)
  const policyLabel = (p) => ({ confirm: '每次确认', whitelist: '白名单直发', draft: '仅草稿' }[p] || p)
  const chatTypeLabel = (t, p) => p === 'email' ? '邮件' : ({ p2p: '私聊', group: '群聊' }[t] || '会话')
  const esc = (s) => String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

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
  const INLINE_TOKEN_RE = /!\[([^\]]*)\]\(([^)\s]+)\)|\[(Image|File):\s*([^\]]+)\]/gi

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
    return createMediaChip(label ? `图片 · ${label}` : '图片消息')
  }

  function appendRichTextTokens(target, text, inPre) {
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
      if (match[3]) {
        const kind = match[3].toLowerCase()
        const detail = (match[4] || '').trim()
        if (kind === 'image') {
          target.appendChild(createImageChip(''))
        } else {
          target.appendChild(createMediaChip(detail ? `文件 · ${detail}` : '文件附件'))
        }
      } else {
        target.appendChild(createImageChip(match[1]))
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
      appendSafeNodes(bodyEl, bodyNodes, false)
      if (bodyEl.childNodes.length > 0) cardEl.appendChild(bodyEl)
    }
    return cardEl
  }

  function appendSafeNodes(target, nodes, inPre) {
    const nodeList = Array.from(nodes || [])
    const hasBlockChild = !inPre && nodeList.some(
      (n) => n.nodeType === Node.ELEMENT_NODE && BLOCK_RICH_TAGS.has(n.tagName.toLowerCase())
    )
    for (const node of nodeList) {
      if (node.nodeType === Node.TEXT_NODE) {
        const val = node.nodeValue || ''
        if (hasBlockChild && !val.trim()) continue
        appendRichTextTokens(target, val, inPre)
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
        appendSafeNodes(target, node.childNodes, inPre)
        continue
      }

      if (tag === 'br' || tag === 'hr') {
        target.appendChild(document.createElement(tag))
        continue
      }

      if (tag === 'a') {
        const safeUrl = sanitizeHref(node.getAttribute('href'))
        if (!safeUrl) {
          const fallback = document.createElement('span')
          appendSafeNodes(fallback, node.childNodes, inPre)
          if (fallback.childNodes.length > 0) target.appendChild(fallback)
          continue
        }
        const anchor = document.createElement('a')
        anchor.href = safeUrl
        anchor.target = '_blank'
        anchor.rel = 'noopener noreferrer'
        appendSafeNodes(anchor, node.childNodes, inPre)
        if (!anchor.childNodes.length) anchor.textContent = safeUrl
        target.appendChild(anchor)
        continue
      }

      const el = document.createElement(tag)
      appendSafeNodes(el, node.childNodes, inPre || tag === 'pre')
      target.appendChild(el)
    }
  }

  function renderSafeRichContent(container, raw) {
    container.textContent = ''
    const input = String(raw ?? '')
    if (!input) return
    const doc = new DOMParser().parseFromString(normalizeCustomSelfClosingTags(input), 'text/html')
    const frag = document.createDocumentFragment()
    appendSafeNodes(frag, doc.body ? doc.body.childNodes : [], false)
    container.appendChild(frag)
  }

  function extractPlainTextNodes(nodes, out) {
    for (const node of Array.from(nodes || [])) {
      if (node.nodeType === Node.TEXT_NODE) {
        const text = (node.nodeValue || '')
          .replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, (_, alt) => (alt && alt.trim() ? `[图片 ${alt.trim()}]` : '[图片]'))
          .replace(/\[Image:\s*[^\]]+\]/gi, '[图片]')
          .replace(/\[File:\s*([^\]]+)\]/gi, (_, name) => `[文件] ${name.trim()}`)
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

  function openDrawer(tab, preselectPlatform) {
    state.drawerTab = tab
    document.getElementById('contextDrawer').hidden = false
    document.querySelectorAll('.im-drawer-tabs button').forEach((b) => b.classList.toggle('active', b.dataset.ctx === tab))
    document.getElementById('ctx-accounts').hidden = tab !== 'accounts'
    document.getElementById('ctx-rules').hidden = tab !== 'rules'
    document.getElementById('ctx-info').hidden = tab !== 'info'
    if (tab === 'rules') void loadRules()
    if (tab === 'accounts' && preselectPlatform) {
      document.getElementById('accPlatform').value = preselectPlatform
      syncEmailFields()
      document.getElementById('accName').focus()
    }
  }
  function closeDrawer() { document.getElementById('contextDrawer').hidden = true }

  document.getElementById('openAccountsBtn').addEventListener('click', () => openDrawer('accounts'))
  document.getElementById('openRulesBtn').addEventListener('click', () => openDrawer('rules'))
  document.getElementById('closeDrawerBtn').addEventListener('click', closeDrawer)
  document.getElementById('threadInfoBtn').addEventListener('click', () => openDrawer('info'))
  document.querySelectorAll('.im-drawer-tabs button').forEach((b) => {
    b.addEventListener('click', () => openDrawer(b.dataset.ctx))
  })

  // Render Onboarding Cards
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
      btn.addEventListener('click', () => openDrawer('accounts', btn.dataset.ob))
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

  async function loadAccounts() {
    const pill = document.getElementById('accStatusPill')
    const errBox = document.getElementById('loadErrorView')
    if (errBox) errBox.hidden = true
    try {
      const res = await runCmd('im-bridge.accounts-list', {})
      state.accounts = res?.items || []
      const count = state.accounts.length
      pill.textContent = count > 0 ? `${count} 个账号已连接` : '未连接账号'
      pill.className = count > 0 ? 'im-pill ok' : 'im-pill'
      document.getElementById('accCountText').textContent = `${count} 个`

      // Toggle Onboarding vs Connected Split Workspace
      document.getElementById('onboardingView').hidden = count > 0
      document.getElementById('inboxSplit').hidden = count === 0

      // Populate source dropdown
      const sel = document.getElementById('sourceFilter')
      const prev = sel.value
      sel.innerHTML = '<option value="all">全部来源</option>' + state.accounts.map((a) =>
        `<option value="${esc(a.id)}">${esc(platformName(a.platform))} · ${esc(a.name)}</option>`
      ).join('')
      if ([...sel.options].some((o) => o.value === prev)) sel.value = prev
      else state.filterSource = 'all'

      renderAccountsList()
      return true
    } catch (e) {
      pill.textContent = '加载失败'
      pill.className = 'im-pill warn'
      if (errBox) {
        const msgEl = document.getElementById('loadErrorMsg')
        if (msgEl) msgEl.textContent = String(e?.message || e || '加载账号失败')
        errBox.hidden = false
      }
      await toast('error', String(e?.message || e))
      return false
    }
  }

  function renderAccountsList() {
    const el = document.getElementById('accountsList')
    if (!state.accounts.length) {
      el.innerHTML = '<div class="im-muted">尚未绑定账号，请在下方添加飞书、钉钉或邮箱。</div>'
      return
    }
    el.innerHTML = ''
    state.accounts.forEach((a) => {
      const item = document.createElement('div')
      item.className = 'im-acc-item'
      item.innerHTML = `
        <div class="im-acc-top">
          <strong>${esc(a.name)}</strong>
          <span class="im-pill ${a.connected ? 'ok' : 'warn'}">${a.connected ? '已连接' : '待授权'}</span>
        </div>
        <div class="im-muted">${esc(platformName(a.platform))} · ${esc(policyLabel(a.send_policy))}</div>
        <div class="im-acc-ops">
          ${(a.platform === 'feishu' || a.platform === 'dingtalk') ? `<button type="button" class="im-btn ghost" data-oauth="${esc(a.id)}">验证授权</button>` : ''}
          <button type="button" class="im-btn ghost" data-sync="${esc(a.id)}">同步</button>
          <button type="button" class="im-btn danger" data-rm="${esc(a.id)}">移除</button>
        </div>
      `
      item.querySelector('[data-oauth]')?.addEventListener('click', async () => {
        try {
          const job = await runCmd('im-bridge.oauth-start', { account_id: a.id })
          await toast(job?.state === 'completed' ? 'success' : 'info', job?.message || `授权状态：${job?.state}`)
          await loadAccounts()
        } catch (e) { await toast('error', String(e.message || e)) }
      })
      item.querySelector('[data-sync]').addEventListener('click', async () => {
        try {
          const r = await runCmd('im-bridge.sync', { account_id: a.id })
          await toast('success', `已同步 ${a.name}（新消息 ${r?.pulled ?? r?.newItems ?? 0} 条）`)
          await loadChats()
        } catch (e) { await toast('error', String(e.message || e)) }
      })
      item.querySelector('[data-rm]').addEventListener('click', async () => {
        try {
          await runCmd('im-bridge.accounts-remove', { id: a.id })
          await toast('success', '已移除账号')
          await loadAccounts()
          await loadChats()
        } catch (e) { await toast('error', String(e.message || e)) }
      })
      el.appendChild(item)
    })
  }

  async function loadChats() {
    if (!state.accounts.length) { state.chats = []; return }
    try {
      const args = state.filterSource !== 'all' ? { account_id: state.filterSource } : {}
      const res = await runCmd('im-bridge.chat-list', args)
      state.chats = res?.items || []
      const unreadTotal = state.chats.reduce((sum, c) => sum + (c.unread_count || 0), 0)
      document.getElementById('unreadFilterBtn').textContent = unreadTotal > 0 ? `未读 (${unreadTotal})` : '未读'
      const chatMeta = document.getElementById('chatCountMeta')
      if (chatMeta) chatMeta.textContent = state.chats.length > 0 ? `${state.chats.length} 个会话` : ''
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
            <span class="im-conv-sub">${esc(formatPreview(c.last_message?.text))}</span>
            ${c.unread_count > 0 ? `<span class="im-unread-dot">${c.unread_count}</span>` : ''}
          </div>
        </div>
      `
      btn.onclick = () => void selectChat(c)
      el.appendChild(btn)
    })
  }

  async function selectChat(chat) {
    state.selectedChatKey = `${chat.account_id}:${chat.chat_id}`
    const acc = state.accounts.find((a) => a.id === chat.account_id)
    const accName = acc?.name || chat.account_id
    document.getElementById('inboxSplit').classList.add('show-thread')
    document.getElementById('threadTitle').textContent = chat.name || chat.chat_id
    document.getElementById('threadMeta').textContent = `${platformName(chat.platform)} · ${accName} · ${chatTypeLabel(chat.chat_type, chat.platform)}`
    document.getElementById('composerSource').textContent = `以 ${platformName(chat.platform)} · ${accName} 身份发送`
    document.getElementById('composerBox').hidden = false
    document.getElementById('threadInfoBtn').hidden = false
    document.getElementById('ctxInfoTab').hidden = false
    document.getElementById('infoBody').innerHTML = `
      <div class="im-kv"><span>会话名称</span><strong>${esc(chat.name || chat.chat_id)}</strong></div>
      <div class="im-kv"><span>所属平台</span><strong>${esc(platformName(chat.platform))}</strong></div>
      <div class="im-kv"><span>连接账号</span><strong>${esc(accName)}</strong></div>
      <div class="im-kv"><span>发信策略</span><strong>${esc(policyLabel(acc?.send_policy || 'confirm'))}</strong></div>
      <div class="im-kv"><span>Chat ID</span><code>${esc(chat.chat_id)}</code></div>
    `
    renderConvList()
    const key = `${chat.account_id}:${chat.chat_id}`
    if (Array.isArray(state.messagesByChat[key])) {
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
    let lastDateKey = ''
    let lastSenderKey = ''
    state.messages.forEach((m) => {
      const dateKey = m.created_at_ms ? new Date(m.created_at_ms).toDateString() : ''
      if (dateKey && dateKey !== lastDateKey) {
        lastDateKey = dateKey
        lastSenderKey = ''
        const sep = document.createElement('div')
        sep.className = 'im-date-sep'
        sep.textContent = formatDateLabel(m.created_at_ms)
        el.appendChild(sep)
      }
      const senderKey = `${m.direction}:${m.sender_id || m.sender_name || ''}`
      const grouped = senderKey === lastSenderKey
      lastSenderKey = senderKey

      const row = document.createElement('div')
      row.className = `im-bubble-row ${m.direction}${grouped ? ' grouped' : ''}`
      if (!grouped) {
        const meta = document.createElement('div')
        meta.className = 'im-bubble-meta'
        meta.innerHTML = `
          <span>${esc(m.sender_name || (m.direction === 'outbound' ? '我' : '对方'))}</span>
          <time>${esc(formatTime(m.created_at_ms))}</time>
          ${m.via_agent ? '<span class="im-pill accent">Agent 代发</span>' : ''}
        `
        row.appendChild(meta)
      }
      const bubble = document.createElement('div')
      bubble.className = 'im-bubble'
      renderRichBubble(bubble, m.text)
      row.appendChild(bubble)
      el.appendChild(row)
    })
    el.scrollTop = el.scrollHeight
  }

  async function loadPending() {
    try {
      const res = await runCmd('im-bridge.pending-list', {})
      state.pendingItems = res?.items || []
      renderPendingBanner()
    } catch {
      state.pendingItems = []
      renderPendingBanner()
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

  async function handleSend() {
    const input = document.getElementById('composerInput')
    const text = input.value.trim()
    if (!text || !state.selectedChatKey) return
    const [accountId, chatId] = state.selectedChatKey.split(':')
    try {
      const receipt = await runCmd('im-bridge.ui-send', { account_id: accountId, chat_id: chatId, text })
      input.value = ''
      if (state.missingSendScope && state.missingSendScope.accountId === accountId) {
        clearScopePoll()
        state.missingSendScope = null
        renderPendingBanner()
      }
      await toast('success', receipt?.message_id ? `已发送 (${receipt.message_id})` : '已发送')
      delete state.messagesByChat[state.selectedChatKey]
      const chat = state.chats.find((c) => `${c.account_id}:${c.chat_id}` === state.selectedChatKey)
      if (chat) await selectChat(chat)
    } catch (e) {
      if (isMissingScopeError(e)) {
        await handleMissingSendScope(accountId)
      } else {
        await toast('error', String(e.message || e))
      }
    }
  }
  document.getElementById('sendBtn').addEventListener('click', () => void handleSend())
  const composerEl = document.getElementById('composerInput')
  composerEl.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void handleSend() }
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

  // Account Form + Email Presets
  const accPlatform = document.getElementById('accPlatform')
  function syncEmailFields() { document.getElementById('emailFields').hidden = accPlatform.value !== 'email' }
  accPlatform.addEventListener('change', syncEmailFields)
  document.querySelectorAll('#emailPresets .im-preset').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('#emailPresets .im-preset').forEach((x) => x.classList.toggle('active', x === btn))
      const p = EMAIL_PRESETS[btn.dataset.preset]
      if (p) {
        document.getElementById('emailImapHost').value = p.imap
        document.getElementById('emailImapPort').value = p.imapPort
        document.getElementById('emailSmtpHost').value = p.smtp
        document.getElementById('emailSmtpPort').value = p.smtpPort
      }
    })
  })

  document.getElementById('addAccountForm').addEventListener('submit', async (e) => {
    e.preventDefault()
    const platform = accPlatform.value
    try {
      const saved = await runCmd('im-bridge.accounts-save', {
        platform,
        name: document.getElementById('accName').value.trim(),
        send_policy: document.getElementById('accPolicy').value,
        whitelist: document.getElementById('accWhitelist').value.trim(),
        is_default: state.accounts.filter((a) => a.platform === platform).length === 0 ? 'true' : 'false',
        connected: 'true',
      })
      if (platform === 'email' && saved?.id) {
        await runCmd('im-bridge.email-config', {
          account_id: saved.id,
          username: document.getElementById('emailUsername').value.trim(),
          password: document.getElementById('emailPassword').value,
          mailbox: 'INBOX',
          imap_host: document.getElementById('emailImapHost').value.trim(),
          imap_port: document.getElementById('emailImapPort').value.trim() || '993',
          imap_security: 'tls',
          smtp_host: document.getElementById('emailSmtpHost').value.trim(),
          smtp_port: document.getElementById('emailSmtpPort').value.trim() || '465',
          smtp_security: 'tls',
        })
      }
      e.target.reset()
      syncEmailFields()
      await toast('success', '账号已保存')
      await loadAccounts()
      await loadChats()
    } catch (err) { await toast('error', String(err.message || err)) }
  })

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
    const out = document.getElementById('rulePreviewOut')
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
    document.getElementById('accCountText').textContent = `${count} 个`
    document.getElementById('onboardingView').hidden = count > 0
    document.getElementById('inboxSplit').hidden = count === 0
    const sel = document.getElementById('sourceFilter')
    const prev = sel.value
    sel.innerHTML = '<option value="all">全部来源</option>' + state.accounts.map((a) =>
      `<option value="${esc(a.id)}">${esc(platformName(a.platform))} · ${esc(a.name)}</option>`
    ).join('')
    if ([...sel.options].some((o) => o.value === prev)) sel.value = prev
    else state.filterSource = 'all'
    renderAccountsList()
  }

  function applyPendingItems(items) {
    state.pendingItems = items || []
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

  async function refreshWorkspaceSilently() {
    const data = await runCmd('im-bridge.bootstrap', {}, { cacheable: false })
    applyAccountsState(data?.accounts || [])
    const allChats = data?.chats || []
    state.chats = state.filterSource !== 'all'
      ? allChats.filter((c) => c.account_id === state.filterSource)
      : allChats
    state.messagesByChat = data?.messages_by_chat || {}
    const unreadTotal = state.chats.reduce((sum, c) => sum + (c.unread_count || 0), 0)
    document.getElementById('unreadFilterBtn').textContent = unreadTotal > 0 ? `未读 (${unreadTotal})` : '未读'
    const chatMeta = document.getElementById('chatCountMeta')
    if (chatMeta) chatMeta.textContent = state.chats.length > 0 ? `${state.chats.length} 个会话` : ''
    applyPendingItems(data?.pending || [])
    renderConvList()
    if (state.selectedChatKey && Array.isArray(state.messagesByChat[state.selectedChatKey])) {
      state.messages = state.messagesByChat[state.selectedChatKey]
      renderMessages()
    } else if (!state.selectedChatKey && state.chats.length > 0 && document.documentElement.dataset.size !== 'compact') {
      void selectChat(state.chats[0])
    }
  }

  async function silentBackgroundSync() {
    if (bgSyncInFlight) return
    bgSyncInFlight = true
    try {
      const res = await runCmd('im-bridge.sync', {}, { timeoutMs: 90000 })
      const pulled = Number(res?.pulled ?? res?.newItems ?? 0)
      if (pulled > 0) {
        await refreshWorkspaceSilently()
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
      applyAccountsState(data?.accounts || [])
      state.chats = data?.chats || []
      state.messagesByChat = data?.messages_by_chat || {}
      const unreadTotal = state.chats.reduce((sum, c) => sum + (c.unread_count || 0), 0)
      document.getElementById('unreadFilterBtn').textContent = unreadTotal > 0 ? `未读 (${unreadTotal})` : '未读'
      const chatMeta = document.getElementById('chatCountMeta')
      if (chatMeta) chatMeta.textContent = state.chats.length > 0 ? `${state.chats.length} 个会话` : ''
      applyPendingItems(data?.pending || [])
      if (state.chats.length > 0 && document.documentElement.dataset.size !== 'compact') {
        const first = state.chats[0]
        state.selectedChatKey = `${first.account_id}:${first.chat_id}`
        const acc = state.accounts.find((a) => a.id === first.account_id)
        const accName = acc?.name || first.account_id
        document.getElementById('inboxSplit').classList.add('show-thread')
        document.getElementById('threadTitle').textContent = first.name || first.chat_id
        document.getElementById('threadMeta').textContent = `${platformName(first.platform)} · ${accName} · ${chatTypeLabel(first.chat_type, first.platform)}`
        document.getElementById('composerSource').textContent = `以 ${platformName(first.platform)} · ${accName} 身份发送`
        document.getElementById('composerBox').hidden = false
        document.getElementById('threadInfoBtn').hidden = false
        document.getElementById('ctxInfoTab').hidden = false
        state.messages = data?.first_messages || []
        renderConvList()
        renderMessages()
      } else {
        renderConvList()
      }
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
