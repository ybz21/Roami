(() => {
  const pending = new Map()
  let seq = 0

  function callHost(type, payload) {
    return new Promise((resolve, reject) => {
      const reqId = `im-${++seq}`
      pending.set(reqId, { resolve, reject })
      window.parent.postMessage({ source: 'roami-plugin', type, reqId, payload }, '*')
    })
  }

  function runCmd(command, args = {}) {
    return callHost('plugin:runCommand', { command, args })
  }

  function toast(level, text) {
    return callHost('plugin:toast', { level, text }).catch(() => {})
  }

  function applyContext(ctx) {
    if (!ctx) return
    const root = document.documentElement
    if (ctx.theme) root.dataset.theme = ctx.theme
    if (ctx.tokens) {
      for (const [k, v] of Object.entries(ctx.tokens)) {
        root.style.setProperty(k, v)
      }
    }
    if (ctx.layout) {
      root.dataset.size = ctx.layout.size || 'large'
      root.dataset.pointer = ctx.layout.pointer || 'fine'
    }
    if (ctx.subRoute) {
      handleSubRoute(ctx.subRoute)
    }
  }

  window.addEventListener('message', (event) => {
    const msg = event.data
    if (!msg || msg.source !== 'roami-host') return
    if (msg.type === 'host:init' || msg.type === 'host:context') {
      applyContext(msg.context)
      return
    }
    if (msg.type === 'host:response' && pending.has(msg.reqId)) {
      const { resolve, reject } = pending.get(msg.reqId)
      pending.delete(msg.reqId)
      if (msg.ok) resolve(msg.data)
      else reject(new Error(msg.error || 'HOST_ERROR'))
    }
  })

  const PLATFORMS = [
    { id: 'feishu', name: '飞书', desc: '多账号个人消息、同事消歧、机器人管家与入站规则', svg: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><path d="M4.2 5.2c2.9 1.6 6.2 4.1 8.4 7.3L8.7 15.1C6.6 12.2 4.8 9.2 4.2 5.2Z" fill="#00D6B9"/><path d="M12.6 12.5c2.2-1.8 4.9-3.1 7.4-3.7-.7 3.7-2.8 7-6 9.1-1.9 1.3-4.2 2-6.5 2.1l5.1-7.5Z" fill="#3370FF"/><path d="M7.5 20c1.4-2.1 2.7-4.4 5.1-7.5L8.7 15.1C7.8 16.6 7.4 18.2 7.5 20Z" fill="#133C9A"/></svg>' },
    { id: 'dingtalk', name: '钉钉', desc: '多组织 OAuth 接入、私聊/群聊收发与告警联动', svg: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><rect x="2" y="2" width="20" height="20" rx="5.5" fill="#0089FF"/><path d="M16.9 7.4c-1.8.4-4.7-.1-6.9-1.1-.6-.3-1.2.2-1 1 .5 1.8 1.9 3.6 4.1 4.2-1.5.4-3.1.2-4.3-.2-.5-.2-.9.3-.7.8.6 1.5 2.1 2.6 4.1 2.8l-.8 3.2c-.1.4.4.7.7.4l4.8-5.1c.4-.4.1-1-.4-1h-1.8l2.5-4c.3-.5-.1-1.1-.7-1Z" fill="#FFFFFF"/></svg>' },
    { id: 'email', name: '邮箱', desc: '纯 Go IMAP/SMTP 实时收发，支持工作邮箱与 Gmail 多账号', svg: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><rect x="2.5" y="4.5" width="19" height="15" rx="3" fill="#2563EB" fill-opacity="0.16" stroke="#3B82F6" stroke-width="1.6"/><path d="M3.5 6.5 12 13l8.5-6.5" stroke="#EF4444" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg>' },
    { id: 'slack', name: 'Slack', desc: '频道与私聊同步、Token 接入与团队协作消息', svg: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none"><path d="M6.2 14.2a1.8 1.8 0 1 1-1.8-1.8h1.8v1.8Zm.9 0a1.8 1.8 0 1 1 3.6 0v4.6a1.8 1.8 0 1 1-3.6 0v-4.6Z" fill="#E01E5A"/><path d="M9.8 6.2a1.8 1.8 0 1 1 1.8-1.8v1.8H9.8Zm0 .9a1.8 1.8 0 1 1 0 3.6H5.2a1.8 1.8 0 1 1 0-3.6h4.6Z" fill="#36C5F0"/><path d="M17.8 9.8a1.8 1.8 0 1 1 1.8 1.8h-1.8V9.8Zm-.9 0a1.8 1.8 0 1 1-3.6 0V5.2a1.8 1.8 0 1 1 3.6 0v4.6Z" fill="#2EB67D"/><path d="M14.2 17.8a1.8 1.8 0 1 1-1.8 1.8v-1.8h1.8Zm0-.9a1.8 1.8 0 1 1 0-3.6h4.6a1.8 1.8 0 1 1 0 3.6h-4.6Z" fill="#ECB22E"/></svg>' },
    { id: 'github', name: 'GitHub', desc: '只读聚合个人 Inbox 通知与 Issues/PR 评论动态', svg: '<svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor"><path d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z"/></svg>' },
  ]

  const state = {
    activeTab: 'messages',
    accounts: [],
    chats: [],
    selectedAccount: 'all',
    filterUnread: 'all',
    filterType: 'all',
    selectedChatKey: '',
    messages: [],
    rules: null,
    ruleView: 'visual',
    infoOpen: false,
  }

  const platformName = (p) => ({ feishu: '飞书', dingtalk: '钉钉', email: '邮箱', slack: 'Slack', github: 'GitHub' }[p] || p)
  const policyLabel = (p) => ({ confirm: '每次确认', whitelist: '白名单直发', draft: '仅保存草稿' }[p] || p)
  const chatTypeLabel = (t, p) => p === 'email' ? '邮件' : ({ p2p: '私聊', group: '群聊' }[t] || '会话')

  function esc(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
  }

  function formatTime(ms) {
    if (!ms) return ''
    const d = new Date(ms)
    const now = new Date()
    const pad = (n) => String(n).padStart(2, '0')
    if (d.toDateString() === now.toDateString()) {
      return `${pad(d.getHours())}:${pad(d.getMinutes())}`
    }
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  }

  function switchTab(tab) {
    state.activeTab = tab
    document.querySelectorAll('.im-tab').forEach((b) => {
      const active = b.dataset.tab === tab
      b.classList.toggle('active', active)
      b.setAttribute('aria-selected', String(active))
    })
    document.querySelectorAll('.im-panel').forEach((p) => p.classList.toggle('active', p.id === `panel-${tab}`))
    if (tab === 'rules') void loadRules()
    if (tab === 'accounts') void loadAccounts()
    if (tab === 'messages') { void loadChats(); void loadPending() }
  }

  function handleSubRoute(subRoute) {
    const clean = String(subRoute || '').replace(/^\/+/, '').toLowerCase()
    if (!clean) return
    if (clean === 'accounts' || clean === 'rules' || clean === 'messages') {
      switchTab(clean)
      return
    }
    const plat = PLATFORMS.find((p) => p.id === clean)
    if (plat) {
      switchTab('accounts')
      openAddAccountForm(plat.id)
    }
  }

  // Tab clicks
  document.querySelectorAll('.im-tab').forEach((btn) => {
    btn.addEventListener('click', () => switchTab(btn.dataset.tab))
  })

  // Top Sync button
  document.getElementById('topSyncBtn').addEventListener('click', async () => {
    const btn = document.getElementById('topSyncBtn')
    btn.disabled = true
    try {
      const res = await runCmd('im-bridge.sync', {})
      const pulled = res?.pulled ?? res?.newItems ?? 0
      await toast('success', `同步完成，拉取 ${pulled} 条新消息`)
      await loadAccounts()
      await loadChats()
      await loadPending()
    } catch (e) {
      await toast('error', String(e.message || e))
    } finally {
      btn.disabled = false
    }
  })

  // Filters
  document.querySelectorAll('[data-filter-unread]').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.filterUnread = btn.dataset.filterUnread
      document.querySelectorAll('[data-filter-unread]').forEach((b) => b.classList.toggle('active', b === btn))
      renderConvList()
    })
  })
  document.querySelectorAll('[data-filter-type]').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.filterType = btn.dataset.filterType
      document.querySelectorAll('[data-filter-type]').forEach((b) => b.classList.toggle('active', b === btn))
      renderConvList()
    })
  })

  async function loadPending() {
    const banner = document.getElementById('pendingBanner')
    try {
      const res = await runCmd('im-bridge.pending-list', {})
      const items = res?.items || []
      if (!items.length) {
        banner.hidden = true
        banner.innerHTML = ''
        return
      }
      banner.hidden = false
      banner.innerHTML = ''
      items.forEach((item) => {
        const row = document.createElement('div')
        row.className = 'im-pending-item'
        const info = document.createElement('div')
        info.className = 'im-pending-text'
        info.innerHTML = `<span class="im-pill warn">待确认发信</span><strong>${esc(platformName(item.platform))} · ${esc(item.account_name)}</strong><span>发给 ${esc(item.chat_name || item.chat_id)}：${esc(item.text)}</span>`
        const actions = document.createElement('div')
        actions.className = 'im-btn-group'
        const okBtn = document.createElement('button')
        okBtn.type = 'button'
        okBtn.className = 'im-btn primary'
        okBtn.textContent = '确认发送'
        okBtn.onclick = async () => {
          try {
            const rec = await runCmd('im-bridge.confirm-send', {
              confirm_id: item.confirm_id,
              confirm_token: item.confirm_token,
            })
            await toast('success', rec?.message_id ? `已发送 (${rec.message_id})` : '已发送')
            await loadPending()
            await loadChats()
          } catch (err) {
            await toast('error', String(err.message || err))
          }
        }
        const cancelBtn = document.createElement('button')
        cancelBtn.type = 'button'
        cancelBtn.className = 'im-btn'
        cancelBtn.textContent = '取消'
        cancelBtn.onclick = async () => {
          await runCmd('im-bridge.pending-cancel', { confirm_id: item.confirm_id })
          await loadPending()
        }
        actions.appendChild(okBtn)
        actions.appendChild(cancelBtn)
        row.appendChild(info)
        row.appendChild(actions)
        banner.appendChild(row)
      })
    } catch {
      banner.hidden = true
    }
  }

  async function loadAccounts() {
    try {
      const res = await runCmd('im-bridge.accounts-list', {})
      state.accounts = res?.items || []
      const badge = document.getElementById('tabAccBadge')
      badge.textContent = String(state.accounts.length)
      badge.hidden = state.accounts.length === 0
      document.getElementById('accCountLabel').textContent = `${state.accounts.length} 个账号`
      renderAccountStrip()
      renderPlatformCatalog()
      renderAccountsList()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  function renderAccountStrip() {
    const strip = document.getElementById('accountStrip')
    if (state.accounts.length <= 1) {
      strip.hidden = true
      state.selectedAccount = 'all'
      return
    }
    strip.hidden = false
    strip.innerHTML = ''
    const allBtn = document.createElement('button')
    allBtn.type = 'button'
    allBtn.className = 'im-chip' + (state.selectedAccount === 'all' ? ' active' : '')
    allBtn.textContent = `全部账号 (${state.accounts.length})`
    allBtn.onclick = () => { state.selectedAccount = 'all'; renderAccountStrip(); void loadChats() }
    strip.appendChild(allBtn)

    state.accounts.forEach((a) => {
      const b = document.createElement('button')
      b.type = 'button'
      b.className = 'im-chip' + (state.selectedAccount === a.id ? ' active' : '')
      b.textContent = `${platformName(a.platform)} · ${a.name}`
      b.onclick = () => { state.selectedAccount = a.id; renderAccountStrip(); void loadChats() }
      strip.appendChild(b)
    })
  }

  function renderPlatformCatalog() {
    const grid = document.getElementById('platformCatalog')
    grid.innerHTML = ''
    PLATFORMS.forEach((p) => {
      const count = state.accounts.filter((a) => a.platform === p.id).length
      const card = document.createElement('div')
      card.className = 'im-platform-card'
      card.innerHTML = `
        <div>
          <div class="im-platform-top">
            <div class="im-platform-id">
              <span class="im-platform-icon">${p.svg}</span>
              <span>${esc(p.name)}</span>
            </div>
            ${count > 0 ? `<span class="im-pill ok">${count} 已连接</span>` : '<span class="im-pill">未连接</span>'}
          </div>
          <p class="im-platform-desc">${esc(p.desc)}</p>
        </div>
        <div class="im-platform-foot">
          <span class="im-muted">${p.id === 'github' ? '只读同步' : '支持多账号'}</span>
          <button type="button" class="im-btn ghost" data-add-plat="${p.id}">添加</button>
        </div>
      `
      card.querySelector('[data-add-plat]').addEventListener('click', () => openAddAccountForm(p.id))
      grid.appendChild(card)
    })
  }

  function renderAccountsList() {
    const container = document.getElementById('accountsList')
    if (!state.accounts.length) {
      container.innerHTML = `
        <div class="im-empty">
          <p>尚未绑定任何连接器账号。点击上方平台卡片添加飞书、钉钉或邮箱，或一键导入本地 SuperWork 数据。</p>
          <div class="im-btn-group">
            <button type="button" class="im-btn primary" id="emptyAddBtn">添加第一个账号</button>
            <button type="button" class="im-btn" id="emptyImportBtn">从 SuperWork 导入</button>
          </div>
        </div>
      `
      container.querySelector('#emptyAddBtn')?.addEventListener('click', () => openAddAccountForm('feishu'))
      container.querySelector('#emptyImportBtn')?.addEventListener('click', () => {
        document.getElementById('importSwForm').hidden = false
      })
      return
    }
    container.innerHTML = ''
    state.accounts.forEach((a) => {
      const row = document.createElement('div')
      row.className = 'im-acc-row'
      row.innerHTML = `
        <div class="im-acc-info">
          <div class="im-acc-title">
            <span>${esc(a.name)}</span>
            <span class="im-pill">${esc(platformName(a.platform))}</span>
            ${a.connected ? '<span class="im-pill ok">已连接</span>' : '<span class="im-pill warn">待授权</span>'}
            ${a.is_default ? '<span class="im-pill accent">默认</span>' : ''}
            <span class="im-pill">${esc(policyLabel(a.send_policy))}</span>
          </div>
          <div class="im-muted">ID: ${esc(a.id)}${a.whitelist?.length ? ' · 白名单: ' + esc(a.whitelist.join(', ')) : ''}</div>
        </div>
        <div class="im-btn-group">
          ${(a.platform === 'feishu' || a.platform === 'dingtalk') ? `<button type="button" class="im-btn" data-oauth="${esc(a.id)}">验证授权</button>` : ''}
          ${a.platform === 'email' ? `<button type="button" class="im-btn" data-email-cfg="${esc(a.id)}">配置 IMAP/SMTP</button>` : ''}
          <button type="button" class="im-btn ghost" data-sync-acc="${esc(a.id)}">同步</button>
          <button type="button" class="im-btn danger" data-remove="${esc(a.id)}">移除</button>
        </div>
      `
      const oauthBtn = row.querySelector('[data-oauth]')
      if (oauthBtn) {
        oauthBtn.addEventListener('click', async () => {
          try {
            const job = await runCmd('im-bridge.oauth-start', { account_id: a.id })
            await toast(job?.state === 'completed' ? 'success' : 'info', job?.message || `授权状态：${job?.state}`)
            await loadAccounts()
          } catch (e) {
            await toast('error', String(e.message || e))
          }
        })
      }
      const emailCfgBtn = row.querySelector('[data-email-cfg]')
      if (emailCfgBtn) {
        emailCfgBtn.addEventListener('click', () => {
          document.getElementById('editEmailAccId').value = a.id
          document.getElementById('editEmailTitle').textContent = `配置邮箱 IMAP / SMTP · ${a.name}`
          document.getElementById('editEmailForm').hidden = false
          document.getElementById('editEmailForm').scrollIntoView({ behavior: 'smooth', block: 'nearest' })
        })
      }
      row.querySelector('[data-sync-acc]').addEventListener('click', async () => {
        try {
          const res = await runCmd('im-bridge.sync', { account_id: a.id })
          await toast('success', `已同步 ${a.name}（新消息 ${res?.pulled ?? res?.newItems ?? 0} 条）`)
          await loadChats()
        } catch (e) {
          await toast('error', String(e.message || e))
        }
      })
      row.querySelector('[data-remove]').addEventListener('click', async () => {
        try {
          await runCmd('im-bridge.accounts-remove', { id: a.id })
          await toast('success', '已移除账号')
          await loadAccounts()
        } catch (e) {
          await toast('error', String(e.message || e))
        }
      })
      container.appendChild(row)
    })
  }

  async function loadChats() {
    try {
      const args = state.selectedAccount !== 'all' ? { account_id: state.selectedAccount } : {}
      const res = await runCmd('im-bridge.chat-list', args)
      state.chats = res?.items || []
      const totalUnread = state.chats.reduce((acc, c) => acc + (c.unread_count || 0), 0)
      const badge = document.getElementById('tabUnreadBadge')
      badge.textContent = String(totalUnread)
      badge.hidden = totalUnread === 0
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
      if (state.filterType === 'email' && c.platform !== 'email') return false
      if (state.filterType === 'p2p' && (c.platform === 'email' || c.chat_type === 'group')) return false
      if (state.filterType === 'group' && c.chat_type !== 'group') return false
      if (q && !`${c.name} ${c.last_message?.sender_name || ''} ${c.last_message?.text || ''}`.toLowerCase().includes(q)) return false
      return true
    })
    const el = document.getElementById('convList')
    if (!list.length) {
      el.innerHTML = `
        <div class="im-empty">
          <p>${state.chats.length ? '当前筛选条件下没有匹配的会话' : '暂无已同步会话。绑定飞书、钉钉或邮箱账号后，消息将自动汇总于此。'}</p>
          ${!state.chats.length ? `
            <div class="im-btn-group">
              <button type="button" class="im-btn primary" id="convGoAccBtn">配置连接器账号</button>
              <button type="button" class="im-btn" id="convImportBtn">从 SuperWork 导入</button>
            </div>
          ` : ''}
        </div>
      `
      el.querySelector('#convGoAccBtn')?.addEventListener('click', () => switchTab('accounts'))
      el.querySelector('#convImportBtn')?.addEventListener('click', () => {
        switchTab('accounts')
        document.getElementById('importSwForm').hidden = false
      })
      return
    }
    el.innerHTML = ''
    list.forEach((c) => {
      const key = `${c.account_id}:${c.chat_id}`
      const title = c.name || c.chat_id
      const initial = Array.from(title)[0] || 'M'
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'im-conv-row' + (state.selectedChatKey === key ? ' active' : '')
      btn.innerHTML = `
        <span class="im-avatar ${esc(c.platform)}">${esc(initial)}</span>
        <div class="im-conv-body">
          <div class="im-conv-top">
            <span class="im-conv-name">${esc(title)}</span>
            <span class="im-conv-time">${esc(formatTime(c.last_message?.created_at_ms))}</span>
          </div>
          <div class="im-conv-mid">
            <span class="im-conv-sub">${esc(c.last_message?.text || '暂无消息内容')}</span>
            ${c.unread_count > 0 ? `<span class="im-tab-badge">${c.unread_count}</span>` : ''}
          </div>
          <div class="im-conv-tags">
            <span class="im-mini-tag">${esc(platformName(c.platform))}</span>
            <span class="im-mini-tag">${esc(chatTypeLabel(c.chat_type, c.platform))}</span>
          </div>
        </div>
      `
      btn.onclick = () => selectChat(c)
      el.appendChild(btn)
    })
  }

  async function selectChat(chat) {
    state.selectedChatKey = `${chat.account_id}:${chat.chat_id}`
    const acc = state.accounts.find((a) => a.id === chat.account_id)
    const accName = acc?.name || chat.account_id
    document.getElementById('msgSplit').classList.add('show-thread')
    document.getElementById('threadTitle').textContent = chat.name || chat.chat_id
    document.getElementById('threadMeta').textContent = `${platformName(chat.platform)} · ${accName} · ${chatTypeLabel(chat.chat_type, chat.platform)}`
    document.getElementById('composerSource').textContent = `以 ${platformName(chat.platform)} · ${accName} 身份发送`
    document.getElementById('composerInput').disabled = chat.platform === 'github'
    document.getElementById('sendBtn').disabled = chat.platform === 'github'
    document.getElementById('toggleInfoBtn').hidden = false
    renderInfoDrawer(chat, acc)
    renderConvList()
    try {
      const res = await runCmd('im-bridge.message-list', { account_id: chat.account_id, chat_id: chat.chat_id, limit: '50' })
      state.messages = res?.items || []
      renderMessages()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  function renderInfoDrawer(chat, acc) {
    const body = document.getElementById('infoBody')
    body.innerHTML = `
      <div class="im-kv"><span>会话名称</span><strong>${esc(chat.name || chat.chat_id)}</strong></div>
      <div class="im-kv"><span>所属平台</span><strong>${esc(platformName(chat.platform))}</strong></div>
      <div class="im-kv"><span>连接账号</span><strong>${esc(acc?.name || chat.account_id)}</strong></div>
      <div class="im-kv"><span>会话类型</span><strong>${esc(chatTypeLabel(chat.chat_type, chat.platform))}</strong></div>
      <div class="im-kv"><span>Chat ID</span><code>${esc(chat.chat_id)}</code></div>
      <div class="im-kv"><span>Agent 发信策略</span><strong>${esc(policyLabel(acc?.send_policy || 'confirm'))}</strong></div>
    `
  }

  document.getElementById('toggleInfoBtn').addEventListener('click', () => {
    state.infoOpen = !state.infoOpen
    document.getElementById('infoPane').hidden = !state.infoOpen
  })
  document.getElementById('closeInfoBtn').addEventListener('click', () => {
    state.infoOpen = false
    document.getElementById('infoPane').hidden = true
  })

  function renderMessages() {
    const el = document.getElementById('msgList')
    if (!state.messages.length) {
      el.innerHTML = '<div class="im-empty"><p>暂无消息记录</p></div>'
      return
    }
    el.innerHTML = ''
    state.messages.forEach((m) => {
      const row = document.createElement('div')
      row.className = `im-bubble-row ${m.direction}`
      const meta = document.createElement('div')
      meta.className = 'im-bubble-meta'
      const sender = m.sender_name || (m.direction === 'outbound' ? '我' : '对方')
      meta.innerHTML = `
        <span>${esc(sender)}</span>
        <span>${esc(formatTime(m.created_at_ms))}</span>
        ${m.via_agent ? '<span class="im-pill accent">Agent 代发</span>' : ''}
        ${m.direction === 'inbound' && m.read_state === 'unread' ? '<span class="im-pill warn">未读</span>' : ''}
      `
      const bubble = document.createElement('div')
      bubble.className = 'im-bubble'
      bubble.textContent = m.text
      row.appendChild(meta)
      row.appendChild(bubble)
      el.appendChild(row)
    })
    el.scrollTop = el.scrollHeight
  }

  document.getElementById('mobileBackBtn').addEventListener('click', () => {
    document.getElementById('msgSplit').classList.remove('show-thread')
  })
  document.getElementById('convSearch').addEventListener('input', renderConvList)

  async function handleSend() {
    const input = document.getElementById('composerInput')
    const text = input.value.trim()
    if (!text || !state.selectedChatKey) return
    const [accountId, chatId] = state.selectedChatKey.split(':')
    try {
      const receipt = await runCmd('im-bridge.ui-send', {
        account_id: accountId,
        chat_id: chatId,
        text,
      })
      input.value = ''
      await toast('success', receipt?.message_id ? `已发送 (${receipt.message_id})` : '已提交发送')
      const chat = state.chats.find((c) => `${c.account_id}:${c.chat_id}` === state.selectedChatKey)
      if (chat) await selectChat(chat)
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }
  document.getElementById('sendBtn').addEventListener('click', () => void handleSend())
  document.getElementById('composerInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void handleSend() }
  })

  // Add Account Form & Dynamic Email Fields
  const addForm = document.getElementById('addAccountForm')
  const accPlatformEl = document.getElementById('accPlatform')
  function syncAddFormFields() {
    const p = accPlatformEl.value
    document.getElementById('emailFields').hidden = p !== 'email'
    document.getElementById('cliHomeField').hidden = p !== 'feishu' && p !== 'dingtalk'
  }
  function openAddAccountForm(platform) {
    if (platform) accPlatformEl.value = platform
    syncAddFormFields()
    addForm.hidden = false
    addForm.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  }
  accPlatformEl.addEventListener('change', syncAddFormFields)
  document.getElementById('addAccountToggle').addEventListener('click', () => {
    if (addForm.hidden) openAddAccountForm()
    else addForm.hidden = true
  })
  document.getElementById('cancelAddAccount').addEventListener('click', () => { addForm.hidden = true })
  addForm.addEventListener('submit', async (e) => {
    e.preventDefault()
    const platform = accPlatformEl.value
    try {
      const saved = await runCmd('im-bridge.accounts-save', {
        platform,
        name: document.getElementById('accName').value.trim(),
        send_policy: document.getElementById('accPolicy').value,
        whitelist: document.getElementById('accWhitelist').value.trim(),
        cli_home: document.getElementById('accCliHome').value.trim(),
        is_default: document.getElementById('accDefault').checked ? 'true' : 'false',
        connected: platform === 'email' ? 'true' : 'true',
      })
      if (platform === 'email' && saved?.id) {
        const imapHost = document.getElementById('emailImapHost').value.trim()
        const smtpHost = document.getElementById('emailSmtpHost').value.trim()
        const username = document.getElementById('emailUsername').value.trim()
        if (imapHost || smtpHost || username) {
          await runCmd('im-bridge.email-config', {
            account_id: saved.id,
            username,
            password: document.getElementById('emailPassword').value,
            mailbox: document.getElementById('emailMailbox').value.trim() || 'INBOX',
            imap_host: imapHost,
            imap_port: document.getElementById('emailImapPort').value.trim() || '993',
            imap_security: document.getElementById('emailImapSec').value,
            smtp_host: smtpHost,
            smtp_port: document.getElementById('emailSmtpPort').value.trim() || '465',
            smtp_security: document.getElementById('emailSmtpSec').value,
          })
        }
      }
      addForm.reset()
      addForm.hidden = true
      await toast('success', '账号已保存')
      await loadAccounts()
    } catch (err) {
      await toast('error', String(err.message || err))
    }
  })

  // Edit Email IMAP/SMTP form
  const editEmailForm = document.getElementById('editEmailForm')
  document.getElementById('cancelEditEmail').addEventListener('click', () => { editEmailForm.hidden = true })
  editEmailForm.addEventListener('submit', async (e) => {
    e.preventDefault()
    try {
      await runCmd('im-bridge.email-config', {
        account_id: document.getElementById('editEmailAccId').value,
        username: document.getElementById('editEmailUsername').value.trim(),
        password: document.getElementById('editEmailPassword').value,
        mailbox: document.getElementById('editEmailMailbox').value.trim() || 'INBOX',
        imap_host: document.getElementById('editEmailImapHost').value.trim(),
        imap_port: document.getElementById('editEmailImapPort').value.trim() || '993',
        imap_security: document.getElementById('editEmailImapSec').value,
        smtp_host: document.getElementById('editEmailSmtpHost').value.trim(),
        smtp_port: document.getElementById('editEmailSmtpPort').value.trim() || '465',
        smtp_security: document.getElementById('editEmailSmtpSec').value,
      })
      editEmailForm.reset()
      editEmailForm.hidden = true
      await toast('success', '邮箱 IMAP/SMTP 配置已保存')
    } catch (err) {
      await toast('error', String(err.message || err))
    }
  })

  // SuperWork SQLite Import
  const importSwForm = document.getElementById('importSwForm')
  document.getElementById('importSwToggle').addEventListener('click', () => { importSwForm.hidden = !importSwForm.hidden })
  document.getElementById('cancelImportSw').addEventListener('click', () => { importSwForm.hidden = true })
  importSwForm.addEventListener('submit', async (e) => {
    e.preventDefault()
    const btn = document.getElementById('submitImportSw')
    btn.disabled = true
    try {
      const res = await runCmd('im-bridge.import-superwork', {
        db: document.getElementById('swDbPath').value.trim(),
        limit: document.getElementById('swLimit').value.trim() || '500',
      })
      importSwForm.hidden = true
      await toast('success', `导入完成：${res?.imported_accounts || 0} 个账号，${res?.imported_messages || 0} 条消息`)
      await loadAccounts()
      await loadChats()
    } catch (err) {
      await toast('error', String(err.message || err))
    } finally {
      btn.disabled = false
    }
  })

  // Dynamic Rule Script & Daily Digest Tab
  document.querySelectorAll('[data-rule-view]').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.ruleView = btn.dataset.ruleView
      document.querySelectorAll('[data-rule-view]').forEach((b) => b.classList.toggle('active', b === btn))
      document.getElementById('ruleVisualView').hidden = state.ruleView !== 'visual'
      document.getElementById('ruleCodeView').hidden = state.ruleView !== 'code'
    })
  })

  function renderRuleVisual(res, code) {
    const container = document.getElementById('ruleVisualView')
    const lines = (code || '').split('\n')
    const blocks = []
    let curComment = ''
    for (const raw of lines) {
      const line = raw.trim()
      if (line.startsWith('#') && !line.startsWith('#!')) {
        curComment = line.replace(/^#+\s*/, '')
      } else if (line.includes('action') && (line.includes('notify') || line.includes('draft_reply') || line.includes('digest') || line.includes('spawn_task') || line.includes('auto_reply'))) {
        const m = line.match(/(notify|draft_reply|digest|spawn_task|auto_reply)/)
        blocks.push({
          title: curComment || `动作规则：${m ? m[1] : 'custom'}`,
          action: m ? m[1] : 'notify',
          snippet: line,
        })
        curComment = ''
      }
    }
    const versions = (res?.versions || []).slice(-5).reverse()
    container.innerHTML = `
      <div class="im-rule-cards">
        ${blocks.length ? blocks.map((b) => `
          <div class="im-rule-card">
            <div class="im-card-head">
              <strong>${esc(b.title)}</strong>
              <span class="im-pill accent">${esc(b.action)}</span>
            </div>
            <p><code>${esc(b.snippet)}</code></p>
          </div>
        `).join('') : '<div class="im-rule-card"><strong>默认规则脚本</strong><p>切换到「rules.py 源码」查看或直接与首页个人智能体对话生成新规则。</p></div>'}
      </div>
      <div class="im-ver-list">
        <span>最近版本：</span>
        ${versions.map((v) => `<span class="im-pill ${v.version === res.active_version ? 'ok' : ''}">v${v.version} · ${esc(v.summary || '更新')}</span>`).join('') || '<span class="im-pill ok">v1</span>'}
      </div>
    `
  }

  async function loadRules() {
    try {
      const res = await runCmd('im-bridge.rule-get', {})
      state.rules = res
      const code = res.draft?.code || res.active?.code || ''
      document.getElementById('ruleVerPill').textContent = `v${res.active_version}`
      document.getElementById('ruleCodeInput').value = code
      renderRuleVisual(res, code)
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
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  document.getElementById('saveDigestBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.digest-config', {
        enabled: document.getElementById('digestEnabled').checked ? 'true' : 'false',
        daily_at: document.getElementById('digestTime').value.trim(),
        scope: document.getElementById('digestScope').value,
      })
      await toast('success', '每日消息总结配置已保存')
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  })

  document.getElementById('runDigestNowBtn').addEventListener('click', async () => {
    const out = document.getElementById('rulePreviewOut')
    try {
      const res = await runCmd('im-bridge.digest-push', {
        hours: '24',
        scope: document.getElementById('digestScope').value,
      })
      const d = res?.digest || {}
      out.hidden = false
      out.textContent = `今日消息摘要包已生成：共 ${d.total_messages || 0} 条消息（未读 ${d.total_unread || 0} 条，${d.chat_count || 0} 个活跃会话）` +
        (res?.pushed ? '\n已推送至首页个人智能体生成三段式总结。' : '')
      await toast('success', res?.pushed ? '已推送今日总结至首页个人智能体' : '已生成今日摘要包')
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  })

  document.getElementById('savePipeBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.inbound-config', {
        enabled: document.getElementById('pipeEnabled').checked ? 'true' : 'false',
        max_action: document.getElementById('pipeMaxAction').value,
        quiet_hours: document.getElementById('pipeQuiet').value.trim(),
        max_wakes_per_hour: document.getElementById('pipeMaxWakes').value.trim() || '12',
      })
      await toast('success', '首页个人智能体通路配置已保存')
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  })

  document.getElementById('previewRuleBtn').addEventListener('click', async () => {
    const out = document.getElementById('rulePreviewOut')
    try {
      await runCmd('im-bridge.rule-draft', { code: document.getElementById('ruleCodeInput').value, summary: '工作区草稿预览' })
      const preview = await runCmd('im-bridge.rule-preview', { hours: '24' })
      out.hidden = false
      out.textContent = `回放窗口：近 ${preview.window_hours}h · 扫描 ${preview.scanned_count} 条 · 命中 ${preview.matched_count} 条\n` +
        ((preview.hits || []).map((h) => `- [${platformName(h.platform)}] ${h.sender}: ${h.text} -> ${h.action}`).join('\n') || '（无命中记录）')
    } catch (e) {
      out.hidden = false
      out.textContent = `校验失败：${e.message || e}`
    }
  })

  document.getElementById('publishRuleBtn').addEventListener('click', async () => {
    try {
      await runCmd('im-bridge.rule-draft', { code: document.getElementById('ruleCodeInput').value, summary: '工作区手动发布' })
      const pub = await runCmd('im-bridge.rule-publish', {})
      await toast('success', `规则脚本 v${pub.active_version} 已发布生效`)
      await loadRules()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  })

  document.getElementById('rollbackRuleBtn').addEventListener('click', async () => {
    try {
      const res = await runCmd('im-bridge.rule-rollback', {})
      await toast('success', `已回滚至 v${res.active_version}`)
      await loadRules()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  })

  // Initial state
  renderPlatformCatalog()
  window.parent.postMessage({ source: 'roami-plugin', type: 'plugin:ready' }, '*')
  void loadAccounts().then(() => { void loadChats(); void loadPending() })
})()
