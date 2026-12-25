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
    if (ctx.tokens) {
      for (const [k, v] of Object.entries(ctx.tokens)) {
        root.style.setProperty(k, v)
      }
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
      return
    }
    if (msg.type === 'host:response' && pending.has(msg.reqId)) {
      const { resolve, reject } = pending.get(msg.reqId)
      pending.delete(msg.reqId)
      if (msg.ok) resolve(msg.data)
      else reject(new Error(msg.error || 'HOST_ERROR'))
    }
  })

  const state = {
    accounts: [],
    chats: [],
    selectedAccount: 'all',
    selectedChatKey: '',
    messages: [],
    rules: null,
  }

  const platformName = (p) => ({ feishu: '飞书', dingtalk: '钉钉', email: '邮箱', slack: 'Slack', github: 'GitHub' }[p] || p)
  const policyLabel = (p) => ({ confirm: '每次确认', whitelist: '白名单直发', draft: '仅保存草稿' }[p] || p)

  // Tabs
  document.querySelectorAll('.im-tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      const tab = btn.dataset.tab
      document.querySelectorAll('.im-tab').forEach((b) => {
        const active = b.dataset.tab === tab
        b.classList.toggle('active', active)
        b.setAttribute('aria-selected', String(active))
      })
      document.querySelectorAll('.im-panel').forEach((p) => p.classList.toggle('active', p.id === `panel-${tab}`))
      if (tab === 'rules') void loadRules()
      if (tab === 'accounts') void loadAccounts()
      if (tab === 'messages') { void loadChats(); void loadPending() }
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
        const card = document.createElement('div')
        card.style.cssText = 'display:flex;align-items:center;gap:8px;flex-wrap:wrap;width:100%;font-size:12px;'
        const info = document.createElement('span')
        info.textContent = `待确认发信 [${platformName(item.platform)} · ${item.account_name} → ${item.chat_name || item.chat_id}]: ${item.text}`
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
        card.appendChild(info)
        card.appendChild(okBtn)
        card.appendChild(cancelBtn)
        banner.appendChild(card)
      })
    } catch {
      banner.hidden = true
    }
  }

  async function loadAccounts() {
    try {
      const res = await runCmd('im-bridge.accounts-list', {})
      state.accounts = res?.items || []
      renderAccountStrip()
      renderAccountsList()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  // Progressive disclosure: hide multi-account strip when <= 1 account exists.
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

  function renderAccountsList() {
    const container = document.getElementById('accountsList')
    if (!state.accounts.length) {
      container.innerHTML = '<div class="im-empty">尚未添加账号。点击右上角「添加账号」绑定飞书、钉钉或邮箱。</div>'
      return
    }
    container.innerHTML = ''
    state.accounts.forEach((a) => {
      const row = document.createElement('div')
      row.className = 'im-acc-row'
      row.innerHTML = `
        <div class="im-acc-info">
          <div class="im-acc-title">
            <span>${a.name}</span>
            <span class="im-pill">${platformName(a.platform)}</span>
            ${a.is_default ? '<span class="im-pill accent">默认</span>' : ''}
            <span class="im-pill ok">${policyLabel(a.send_policy)}</span>
          </div>
          <div class="im-muted">ID: ${a.id}${a.whitelist?.length ? ' · 白名单: ' + a.whitelist.join(', ') : ''}</div>
        </div>
        <div class="im-btn-group">
          ${(a.platform === 'feishu' || a.platform === 'dingtalk') ? `<button type="button" class="im-btn" data-oauth="${a.id}">验证授权</button>` : ''}
          <button type="button" class="im-btn danger" data-remove="${a.id}">移除</button>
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
      renderConvList()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  function renderConvList() {
    const q = (document.getElementById('convSearch').value || '').trim().toLowerCase()
    const list = state.chats.filter((c) => !q || `${c.name} ${c.last_message?.text || ''}`.toLowerCase().includes(q))
    const el = document.getElementById('convList')
    if (!list.length) {
      el.innerHTML = '<div class="im-empty">暂无已同步会话。请先在「连接器与账号」中绑定飞书或钉钉账号。</div>'
      return
    }
    el.innerHTML = ''
    list.forEach((c) => {
      const key = `${c.account_id}:${c.chat_id}`
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'im-conv-row' + (state.selectedChatKey === key ? ' active' : '')
      btn.innerHTML = `
        <div class="im-conv-top">
          <span>${c.name || c.chat_id}</span>
          <span class="im-pill">${platformName(c.platform)}</span>
        </div>
        <div class="im-conv-sub">${c.last_message?.text || ''}</div>
      `
      btn.onclick = () => selectChat(c)
      el.appendChild(btn)
    })
  }

  async function selectChat(chat) {
    state.selectedChatKey = `${chat.account_id}:${chat.chat_id}`
    document.getElementById('msgSplit').classList.add('show-thread')
    document.getElementById('threadTitle').textContent = chat.name || chat.chat_id
    document.getElementById('threadMeta').textContent = `${platformName(chat.platform)} · ${chat.chat_id}`
    document.getElementById('composerSource').textContent = `通过 ${platformName(chat.platform)} (${chat.account_id}) 发送`
    renderConvList()
    try {
      const res = await runCmd('im-bridge.message-list', { account_id: chat.account_id, chat_id: chat.chat_id, limit: '50' })
      state.messages = res?.items || []
      renderMessages()
    } catch (e) {
      await toast('error', String(e.message || e))
    }
  }

  function renderMessages() {
    const el = document.getElementById('msgList')
    if (!state.messages.length) {
      el.innerHTML = '<div class="im-empty">暂无消息记录</div>'
      return
    }
    el.innerHTML = ''
    state.messages.forEach((m) => {
      const row = document.createElement('div')
      row.className = `im-bubble-row ${m.direction}`
      const meta = document.createElement('div')
      meta.className = 'im-bubble-meta'
      meta.textContent = `${m.sender_name || (m.direction === 'outbound' ? '我' : '对方')}${m.via_agent ? ' · Agent 代发' : ''}`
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

  // Add Account Form
  const addForm = document.getElementById('addAccountForm')
  document.getElementById('addAccountToggle').addEventListener('click', () => { addForm.hidden = !addForm.hidden })
  document.getElementById('cancelAddAccount').addEventListener('click', () => { addForm.hidden = true })
  addForm.addEventListener('submit', async (e) => {
    e.preventDefault()
    try {
      await runCmd('im-bridge.accounts-save', {
        platform: document.getElementById('accPlatform').value,
        name: document.getElementById('accName').value.trim(),
        send_policy: document.getElementById('accPolicy').value,
        whitelist: document.getElementById('accWhitelist').value.trim(),
        cli_home: document.getElementById('accCliHome').value.trim(),
        is_default: document.getElementById('accDefault').checked ? 'true' : 'false',
        connected: 'true',
      })
      addForm.reset()
      addForm.hidden = true
      await toast('success', '账号已保存')
      await loadAccounts()
    } catch (err) {
      await toast('error', String(err.message || err))
    }
  })

  // Dynamic Rule Script tab
  async function loadRules() {
    try {
      const res = await runCmd('im-bridge.rule-get', {})
      state.rules = res
      document.getElementById('ruleVerPill').textContent = `v${res.active_version}`
      document.getElementById('ruleCodeInput').value = res.draft?.code || res.active?.code || ''
      if (res.pipeline) {
        document.getElementById('pipeEnabled').checked = !!res.pipeline.enabled
        document.getElementById('pipeMaxAction').value = res.pipeline.max_action || 'draft_reply'
        document.getElementById('pipeQuiet').value = res.pipeline.quiet_hours || ''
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
        (preview.hits || []).map((h) => `- [${platformName(h.platform)}] ${h.sender}: ${h.text} -> ${h.action}`).join('\n')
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

  window.parent.postMessage({ source: 'roami-plugin', type: 'plugin:ready' }, '*')
  void loadAccounts().then(() => { void loadChats(); void loadPending() })
})()
