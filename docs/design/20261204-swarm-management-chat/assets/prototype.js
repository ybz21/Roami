const members = {
  x: { name: 'X 维护', duty: '维护 X 内容与发布记录', task: '核对 X 发布记录', result: '已验收', session: 'missing', round: '53', artifact: true },
  b: { name: 'B 站维护', duty: '维护 B 站投稿与动态', task: '核对投稿清单', result: '已验收', session: 'ready', round: '57' },
  c: { name: '评论运营', duty: '整理评论与待回复事项', task: '整理待回复评论', result: '结果待确认', session: 'unknown', round: '16' },
  d: { name: '数据分析', duty: '汇总各渠道的公开指标', task: '汇总本周渠道数据', result: '运行中', session: 'live', round: '21' },
}
const routes = {
  free: { name: '团队免费路由', cost: '目录确认有免费路径' },
  spare: { name: '备用免费路由', cost: '目录确认有免费路径' },
  fast: { name: '快速聚合路由', cost: '费用未知', blocked: true },
}
const configuration = {
  main: { route: 'free', mode: '独立设置', actual: '渠道 A · Sonnet', actualRound: '上一回合', cost: '免费已核验' },
  review: { route: 'free', mode: '独立设置' },
  x: { route: 'free', mode: '继承团队默认' },
  b: { route: 'free', mode: '独立设置', actual: '渠道 B · Sonnet', actualRound: '第 57 轮', cost: '费用未知' },
  c: { route: 'fast', mode: '独立设置' },
  d: { route: 'free', mode: '继承团队默认', actual: '渠道 A · Sonnet', actualRound: '第 21 轮', cost: '费用未知' },
}
const sessions = {
  missing: ['暂不可用', '找不到匹配的原会话。可以重新读取任务详情，或查看已验收结果。'],
  ready: ['待恢复', '已核对原对话及停止凭据。团队页的恢复入口待实现，可查看任务或向 Main 说明。'],
  unknown: ['暂不可用', '上次执行结果待确认。请先检查执行状态。'],
  live: ['可打开', '已匹配原会话。'],
  restored: ['可打开', '已核对同一原对话的恢复回执。'],
}
const links = [
  ['okr', 'OKR'], ['dashboard', '数据看板'], ['team', '团队'], ['memory', '团队记忆'], ['files', '项目文件'],
]
const state = {
  tab: 'team', recipient: 'x', page: '', pane: '', selected: 'x', model: 'main', task: 'x',
  dispatch: false, teamWork: '', teamTargets: [], history: [], drafts: {}, messages: { group: [], main: [] },
  attach: '', change: '', preview: null, revision: 1, models: {}, modelDrafts: {}, office: false, destination: 'project',
}
const root = document.documentElement
const app = document.querySelector('#app')
const dialog = document.querySelector('#confirm')
const notice = document.querySelector('#notice')
let timer
let pendingConfirmation
let returnFocus
const phone = () => ['compact', 'medium'].includes(root.dataset.size)
const escape = (value = '') => String(value).replace(/[&<>"']/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[char])
const icon = name => `<svg aria-hidden="true"><use href="#icon-${name}"></use></svg>`
const button = (action, label, opts = {}) => {
  const { key = '', glyph, tone = '', only = false, disabled = false, current = false } = opts
  return `<button type="button" class="${only ? 'icon-btn' : 'tt-act'} ${tone}" data-action="${action}" data-key="${key}" ${only ? `aria-label="${label}"` : ''} ${disabled ? 'disabled' : ''} ${current ? 'aria-current="page"' : ''}>${glyph ? icon(glyph) : ''}${only ? '' : label}</button>`
}
const back = (label = '返回') => button('back', label, { glyph: 'Back', only: true })
const status = (text, tone = '') => `<span class="status ${tone}">${text}</span>`
const resultTone = member => member.result === '已验收' || member.result === '运行中' ? 'ok' : member.result === '结果待确认' ? 'warn' : 'muted'
const targetName = id => members[id]?.name || 'Main'
const taskLink = (id, label = '查看任务与产物', tone = '') => button('task', label, { key: id, glyph: 'Checklist', tone })
const artifact = () => `<a class="artifact" href="assets/x-review.txt" target="_blank" rel="noopener">${icon('FileText')}X 发布核对记录${icon('OpenIn')}</a>`
const receipt = () => `<a class="artifact" href="assets/x-acceptance-receipt.json" target="_blank" rel="noopener">${icon('FileText')}查看原始验收凭据${icon('OpenIn')}</a>`
const block = (title, html) => `<section class="block"><h3>${title}</h3>${html}</section>`
const fact = (label, value) => `<div><dt>${label}</dt><dd>${value}</dd></div>`
const memberCanWork = member => !member.retired && !member.paused && !state.dispatch
const rosterState = member => member.retired ? '已退出' : '在队'
const dispatchState = member => member.retired ? '已停止接单' : member.paused ? '接单已暂停' : state.dispatch ? '团队暂停派发' : '可接收'
const teamDispatch = () => state.dispatch ? status('派发已暂停', 'warn') : status('派发开放', 'ok')
const taskActive = member => ['运行中', '正在停止'].includes(member.result)
const unknown = member => member.result === '结果待确认'
const canChat = () => !['stopping', 'blocked', 'paused'].includes(state.teamWork)
const reasonMain = () => state.teamWork === 'blocked' ? '团队停止结果待确认。草稿已保留。' : '团队工作已暂停。草稿已保留。'
const scope = (key) => key === 'group' ? '发到团队群聊' : '发给 Main · 仅本项目'
const focusHeading = () => app.querySelector('.route h2, .center h2, .tt-pagehead h1')?.focus({ preventScroll: true })
function announce(text) {
  notice.textContent = text
  clearTimeout(timer)
  timer = setTimeout(() => { notice.textContent = '' }, 4200)
}
function render({ focus = false } = {}) {
  const oldFocus = document.activeElement
  const active = oldFocus?.dataset.action
  const activeKey = oldFocus?.dataset.key
  const activeId = oldFocus?.id
  const scroll = Object.fromEntries([...app.querySelectorAll('[data-scroll]')].map(el => [el.dataset.scroll, el.scrollTop]))
  app.innerHTML = shell()
  app.querySelectorAll('[data-scroll]').forEach(el => { el.scrollTop = scroll[el.dataset.scroll] || 0 })
  if (!dialog.open) {
    const next = active ? [...app.querySelectorAll('[data-action]')].find(el => el.dataset.action === active && el.dataset.key === activeKey) : activeId && document.getElementById(activeId)
    if (focus) focusHeading()
    else if (next && !next.disabled) next.focus({ preventScroll: true })
  }
}
function go(page, changes = {}) {
  state.history.push({ page: state.page, tab: state.tab, recipient: state.recipient, selected: state.selected, pane: state.pane, destination: state.destination, task: state.task })
  Object.assign(state, changes, { page })
  if (location.protocol !== 'file:') history.pushState({ design: true }, '')
  render({ focus: true })
}
function goBack() {
  if (state.history.length && location.protocol !== 'file:') history.back()
  else restorePage()
}
function restorePage() {
  const previous = state.history.pop()
  if (previous) Object.assign(state, previous)
  else Object.assign(state, { page: '', tab: 'team', destination: 'project', pane: '' })
  render({ focus: true })
}
window.addEventListener('popstate', restorePage)

function shell() {
  const subpage = phone() && state.page
  return `<div class="shell">${subpage ? routePage() : `
    <header class="tt-pagehead">
      ${state.destination === 'project' ? `<a class="icon-btn" href="index.html" aria-label="设计概览">${icon('Back')}</a>` : ''}
      <h1 class="clip" tabindex="-1">${state.destination === 'project' ? 'Roami 宣传 · OKR' : navName(state.destination)}</h1>
      <div class="acts"><span class="demo">交互示例</span>${button('tone', root.dataset.tone === 'light' ? '深色' : '浅色', { tone: 'desktop-only' })}</div>
    </header>
    ${state.destination !== 'project' ? destinationPage() : `
    <nav class="tabs" aria-label="项目导航">${links.map(([key, title]) => button('tab', title, { key, tone: 'tab', current: state.tab === key })).join('')}</nav>
    ${state.tab === 'team' ? team() : projectTab()}
    `}
    ${bottomNav()}
  `}</div>`
}
function navName(key) {
  return { home: '首页', project: '项目', tools: '工具', settings: '设置' }[key]
}
function bottomNav() {
  return `<nav class="bottomnav" aria-label="应用导航">${[['home', 'Home'], ['project', 'Folder'], ['tools', 'Plug'], ['settings', 'Gear']].map(([key, glyph]) =>
    `<button type="button" data-action="destination" data-key="${key}" ${key === state.destination ? 'aria-current="page"' : ''}>${icon(glyph)}${navName(key)}</button>`).join('')}</nav>`
}
function destinationPage() {
  const content = {
    home: `<p class="muted">最近项目</p>${button('destination', 'Roami 宣传 · OKR', { key: 'project', glyph: 'Folder' })}`,
    tools: `<a class="artifact" href="assets/x-review.txt" target="_blank" rel="noopener">${icon('FileText')}示例产物</a>`,
    settings: button('tone', root.dataset.tone === 'light' ? '切换深色' : '切换浅色'),
  }
  return `<main class="content scroll" data-scroll="destination">${content[state.destination]}</main>`
}
function team() {
  return `<div class="bar team-bar">
    <span class="team-mark">${icon('Swarm')}</span><h2 class="clip">Roami 宣传执行</h2>${teamDispatch()}
    <div class="acts">
      ${button('pane', '协作', { key: 'collab', current: state.pane === 'collab', only: phone(), glyph: 'PanelRight' })}
      ${button('manage', '团队管理', { glyph: 'Gear' })}
    </div>
  </div>
  <div class="workspace">
    <nav class="rail scroll" data-scroll="rail" aria-label="团队成员">${roster()}</nav>
    ${phone() ? '' : `<main class="center">${state.page ? routePage() : conversation()}</main>
      ${state.pane ? panel() : ''}`}
  </div>`
}
function roster() {
  const active = Object.entries(members).filter(([, member]) => !member.retired)
  const retired = Object.entries(members).filter(([, member]) => member.retired)
  function row(id, label, sub, glyph, tone = '') {
    return `<button type="button" data-action="recipient" data-key="${id}" ${!phone() && state.recipient === id ? 'aria-current="page"' : ''}>${icon(glyph)}<span><strong>${label}</strong><small class="${tone}">${sub}</small></span></button>`
  }
  return row('group', '群聊', '团队共享讨论', 'Reply') + row('main', 'Main', '项目负责人', 'User') +
    '<h3>成员</h3>' + active.map(([id, member]) => row(id, member.name, member.session === 'missing' ? '原会话暂不可用' : member.result, 'Bot', member.session === 'missing' ? 'warn' : resultTone(member))).join('') +
    (retired.length ? `<details open><summary>历史成员</summary>${retired.map(([id, member]) => row(id, member.name, '已退出', 'Clock')).join('')}</details>` : '')
}
function conversation() {
  const id = state.recipient
  const member = members[id]
  const title = member?.name || (id === 'group' ? '群聊' : 'Main')
  return `<header class="bar subbar">
    ${phone() ? back('返回团队') : ''}<h2 class="clip" tabindex="-1">${title}</h2>
    <div class="acts">${phone() ? '<span class="demo">交互示例</span>' : ''}
      ${member ? button('manage', '成员管理', { key: id, glyph: 'Gear', only: phone() }) :
        id === 'main' ? button('model', '模型', { key: 'main' }) : ''}
      ${!member ? button('pane', '任务', { key: 'tasks' }) : ''}
    </div>
  </header>
  ${member ? memberView(id) : thread(id)}`
}
function memberView(id) {
  const m = members[id]
  const [connection, reason] = sessions[m.session]
  const showSession = ['live', 'restored'].includes(m.session)
  const lastRound = m.artifact ? `<p class="muted">已核对发布清单，记录附在任务中。</p>${artifact()}` : ''
  return `<div class="content scroll member-content" data-scroll="member-${id}">
    <dl class="facts">
      ${fact(taskActive(m) || unknown(m) ? '当前任务' : '上次任务', `<span class="${resultTone(m)}">${m.result}</span>`)}
      ${fact('成员资格', rosterState(m))}
      ${fact('接收工作', dispatchState(m))}
      ${fact('原会话', `<span class="${showSession ? 'ok' : 'warn'}">${connection}</span>`)}
    </dl>
    <div class="member-sections">
    ${block(m.artifact ? '最近验收' : '任务与产物', `<div class="split"><strong>${m.task}</strong><small class="muted">第 ${m.round} 轮</small></div>${lastRound}
      <div class="actions">${taskLink(id, '查看任务与产物', m.artifact || unknown(m) ? 'primary' : '')}</div>`)}
    ${block('原会话', `<p class="muted">${m.retired ? '历史成员仅可查看记录。' : reason}</p>
      <div class="actions">${m.retired ? '' : showSession ? button('session', '打开原会话', { key: id, glyph: 'Terminal' }) :
        button('read', '重试读取', { key: id, glyph: 'Refresh' })}
        ${!m.retired && m.session === 'ready' ? button('operation', '恢复原会话', { key: 'restore:' + id, disabled: true }) : ''}
        ${button('explain', '向 Main 说明', { key: id, glyph: 'Reply' })}</div>
      ${!m.retired && !showSession && m.session !== 'ready' ? `<details class="record"><summary>查看恢复条件</summary><p class="muted">${unknown(m) ? '宿主须确认停止及执行结果。未决外部操作会继续阻止恢复和重放。' : '同一原对话、任务归属、工作区和停止凭据核对通过后，才能请求宿主恢复。'}</p></details>` : ''}`)}
  </div></div>`
}
function thread(key) {
  const messages = state.messages[key]
  const seed = key === 'group' ? '本周各渠道核对结果请附到对应任务。' : '可以发来本项目的目标调整或成员问题。'
  return `<div class="thread">
    <div class="content scroll" data-scroll="chat-${key}">
      ${message('Main', seed, 'Bot')}
      ${messages.map(item => message('你', item.text, 'User', item.receipt)).join('')}
    </div>
    <div class="composer-wrap">
      <form class="tt-composer" data-form="chat" data-recipient="${key}">
        <label class="field-title" for="chat-text">${scope(key)}</label>
        ${key === 'main' && state.attach ? `<div class="split"><small class="muted">附带 ${targetName(state.attach)} · ${members[state.attach].task}</small>${button('detach', '移除引用')}</div>` : ''}
        <textarea id="chat-text" data-draft="${key}" placeholder="${key === 'group' ? '写一条团队消息' : '给 Main 留言'}" rows="2">${escape(state.drafts[key])}</textarea>
        <div class="tt-cbar"><small class="muted">${canChat() || key === 'group' ? (key === 'group' ? '团队成员可见' : '项目 Main 对话') : reasonMain()}</small>
          <button type="submit" aria-label="发送消息" class="tt-send" ${key === 'main' && !canChat() ? 'disabled' : ''}>${icon('Push')}</button>
        </div>
      </form>
    </div>
  </div>`
}
function message(author, text, glyph, receipt = '') {
  return `<article class="message">${icon(glyph)}<div><div class="actions"><strong>${author}</strong>${receipt ? `<small class="muted">${receipt}</small>` : ''}</div><p>${escape(text)}</p></div></article>`
}
function projectTab() {
  if (state.page === 'adjust') return routePage()
  const views = {
    okr: `<section class="block"><div class="split"><h2>宣传目标</h2>${button('adjust', '聊天调整', { glyph: 'Pencil', tone: 'primary' })}</div><p>让用户了解 Roami 的团队协作能力。</p></section>
      ${block('已保存的目标安排', '<p>每周汇总 X 与 B 站表现。</p>')}`,
    dashboard: block('渠道回看', '<p class="muted">从已验收的任务查看公开指标来源。</p>' + taskLink('x')),
    memory: block('协作约定', '<p>把公开指标来源附在相应任务中。</p>'),
    files: block('项目文件', artifact()),
  }
  return `<main class="content scroll" data-scroll="project-${state.tab}"><div class="readable">${views[state.tab]}</div></main>`
}
function routePage() {
  if (state.page === 'conversation') return `<section class="route">${conversation()}</section>`
  const title = { manage: '团队管理', model: '模型设置', adjust: '聊天调整', task: '任务与产物', collab: '协作', session: '原会话' }[state.page]
  return `<section class="route"><header class="bar subbar">${back()}<h2 tabindex="-1">${title}</h2>
    ${phone() ? '<div class="acts"><span class="demo">交互示例</span></div>' : ''}</header>
    <div class="content scroll" data-scroll="page-${state.page}"><div class="readable">
      ${{ manage: manageView, model: modelView, adjust: adjustView, task: taskView, collab: collaboration, session: sessionView }[state.page]?.() || ''}
    </div></div>
  </section>`
}
function panel() {
  return `<aside class="side" aria-label="右侧工作区"><header class="bar">
    ${button('pane', '协作', { key: 'collab', tone: 'tab', current: state.pane === 'collab' })}
    ${button('pane', '任务', { key: 'tasks', tone: 'tab', current: state.pane === 'tasks' })}
    <div class="acts">${button('close-pane', '关闭右栏', { glyph: 'Close', only: true })}</div>
  </header><div class="content scroll" data-scroll="pane-${state.pane}">
    ${state.pane === 'collab' ? collaboration() : taskView()}
  </div></aside>`
}
function collaboration() {
  return `<div class="split"><h3>团队成员</h3>${button('office', state.office ? '成员列表' : '办公室视图')}</div>
    ${state.office ? `<div class="office">${button('recipient', 'Main', { key: 'main', glyph: 'User' })}${Object.entries(members).filter(([, m]) => !m.retired).map(([id, m]) => button('recipient', m.name, { key: id, glyph: 'Bot' })).join('')}</div>` :
      Object.entries(members).filter(([, m]) => !m.retired).map(([id, m]) => `<div class="item">${button('recipient', m.name, { key: id, glyph: 'Bot', tone: 'list-button' })}${status(m.result, resultTone(m))}</div>`).join('')}
  `
}
function taskView() {
  const id = state.task
  const m = members[id]
  if (!m) return Object.entries(members).map(([key, member]) => `<div class="item">${taskLink(key, member.task)}${status(member.result, resultTone(member))}</div>`).join('')
  return `<section class="block"><div class="split"><h3>${m.task}</h3>${status(m.result, resultTone(m))}</div>
    <p class="muted">${m.name} · 第 ${m.round} 轮</p>
    ${m.artifact ? '<p>发布条目已核对，保留原始记录备查。</p>' + artifact() :
      `<p class="muted">${unknown(m) ? '宿主已停止输入，外部动作结果待核对。' : '此轮暂无已验收产物。'}</p>`}
    <div class="actions">
      ${m.result === '运行中' ? button('operation', '停止当前任务', { key: 'stop:' + id, tone: 'danger' }) : ''}
      ${unknown(m) || m.result === '正在停止' ? button('operation', m.reconcileChecked ? '读取对账回执' : '检查执行状态', { key: 'reconcile:' + id }) : ''}
      ${m.result === '已停止' && ['live', 'restored'].includes(m.session) ? button('operation', '继续此任务', { key: 'continue:' + id, disabled: !memberCanWork(m) }) : ''}
    </div>
  </section>
  <details class="record"><summary>执行记录</summary><p class="muted">${m.artifact ? '第 53 轮的验收凭据（样例）。' : m.result === '已验收' ? '验收凭据已记录。' : '等待宿主按当前轮次核对执行凭据。'}</p>${m.artifact ? receipt() : ''}</details>
  ${!phone() ? button('pane-list', '全部任务') : ''}`
}
function sessionView() {
  const m = members[state.selected]
  return block(m.name, `<p>同一原对话的只读记录。</p>${message(m.name, '任务记录已同步到团队工作区。', 'Bot')}${taskLink(state.selected)}`)
}

function manageView() {
  const id = state.selected
  const m = members[id]
  const teamLabel = { stopping: '正在停止', blocked: '停止待确认', paused: '工作已暂停', resuming: '正在恢复' }[state.teamWork]
  const select = `<label class="form-row">成员<select class="model-select" id="manage-target">${Object.entries(members).map(([key, member]) => `<option value="${key}" ${key === id ? 'selected' : ''}>${member.name}${member.retired ? '（已退出）' : ''}</option>`).join('')}</select></label>`
  const retireBlocked = taskActive(m) || unknown(m) || m.session === 'missing'
  return `${block('团队派发', `<div class="split"><p class="muted">控制新任务和定时唤醒的准入。已启动任务可以结算。</p>${teamDispatch()}</div>
    <div class="actions">${button('operation', state.dispatch ? '恢复派发' : '暂停新派发', { key: 'dispatch', disabled: !!state.teamWork })}</div>`)}
  ${block('团队运行', `<p class="muted">停止派发并请求停止 Main 与暂停快照中的任务。</p>
    ${teamLabel ? `<p class="warn">${teamLabel}${state.teamWork === 'blocked' ? ' · 先检查未确认的任务' : ''}</p>` : ''}
    <div class="actions">${state.teamWork === 'blocked' ? taskLink('c', '检查受阻任务') :
      button('operation', state.teamWork === 'paused' ? '恢复团队工作' : '停止并暂停团队工作', { key: 'team-work', tone: state.teamWork ? '' : 'danger', disabled: ['stopping', 'resuming'].includes(state.teamWork) })}</div>`)}
  ${block('成员管理', `${select}<div class="split form-row"><strong>${m.name}</strong><span class="muted">${rosterState(m)} · ${dispatchState(m)}</span></div><p class="muted">${m.duty}</p>
    <div class="actions">
      ${!m.retired ? button('operation', m.paused ? '允许接单' : '暂停接单', { key: 'member-work:' + id, disabled: true }) : ''}
      ${taskLink(id, '查看任务')}
      ${button('model', '模型设置', { key: id })}
      ${m.retired ? button('operation', '恢复成员资格', { key: 'retire:' + id }) :
        button('operation', '退出成员', { key: 'retire:' + id, tone: 'danger', disabled: retireBlocked })}
    </div>
    ${!m.retired ? '<p class="muted">单成员接单开关待实现。</p>' : ''}
    ${retireBlocked && !m.retired ? '<p class="muted">退出前需核实停止和执行结果，并结清派发与委托。</p>' : ''}`)}
  ${block('Main 模型', `<div class="actions">${button('model', '执行模型', { key: 'main' })}${button('model', '审查模型', { key: 'review' })}</div>`)}`
}
function modelView() {
  const id = state.model
  const model = configuration[id]
  const pending = state.models[id]
  const draft = state.modelDrafts[id] || { route: model.route, inherit: model.mode === '继承团队默认' }
  const label = id === 'review' ? 'Main · 审查模型' : id === 'main' ? 'Main · 执行模型' : targetName(id)
  const member = members[id]
  const reason = member && (member.retired ? '历史成员的配置只读。' : taskActive(member) ? '当前任务运行中，停止结清后才能提交。' : unknown(member) ? '先检查执行状态。' : ['missing', 'ready'].includes(member.session) ? '原会话尚未打开，当前配置只读。' : '')
  return block(label, `<dl class="model-facts">
    ${fact('模型来源', model.mode)}
    ${fact('已配置路由', routes[model.route].name)}
    ${fact('最近一次实际模型', model.actual ? model.actual + ' · ' + model.actualRound : '实际模型未确认')}
    ${fact('该次费用', model.cost || '费用未知')}
    ${fact('生效状态', pending?.state === 'pending' ? '待回执 · ' + routes[pending.route].name : pending?.state === 'applied' ? '配置已应用 · 下轮请求时核验' : '已读取配置')}
  </dl>
  ${reason ? `<p class="muted form-row">${reason}</p>` : pending?.state === 'pending' ?
    `<div class="actions">${button('model-receipt', '检查回执', { key: id })}</div>` :
    `<form class="form-row" data-form="model">
      ${member ? `<label class="check-option"><input type="checkbox" id="model-inherit" ${draft.inherit ? 'checked' : ''}> 继承团队默认</label>` : ''}
      <label for="route-select">选择受管路由</label>
      <select class="model-select" id="route-select" ${draft.inherit ? 'disabled' : ''}>${Object.entries(routes).map(([key, value]) => `<option value="${key}" ${key === draft.route ? 'selected' : ''} ${value.blocked ? 'disabled' : ''}>${value.name} · ${value.cost}</option>`).join('')}</select>
      <p class="muted">费用未知的路由暂不可选。新配置用于后续请求。</p>
      <div class="actions"><button type="submit" class="tt-act primary">确认选用</button></div>
    </form>`}
  `)
}
function adjustView() {
  const preview = state.preview
  const attachments = preview?.attach ? `${targetName(preview.attach)} · ${members[preview.attach].task}` : '无'
  if (preview) return `${block('发送前确认', `<dl class="model-facts">
    ${fact('接收方', 'Main')}
    ${fact('作用范围', 'Roami 宣传 · 本项目')}
    ${fact('关联任务', attachments)}
    ${fact('拟调整', preview.change || '提交说明，由 Main 评估')}
  </dl><p class="preview-text form-row">${escape(preview.text)}</p>
  <p class="muted form-row">${canChat() ? 'Main 收到后按权限评估。项目是否更新以保存回执为准。' : reasonMain()}</p>
  <div class="actions">${button('edit-preview', '返回编辑')}${button('submit-preview', '确认发给 Main', { tone: 'primary', disabled: !canChat() })}</div>`)}`
  return `${block('已保存的目标安排', '<p>每周汇总 X 与 B 站表现。</p>')}
    <form class="form-row" data-form="adjust">
      <label for="adjust-text">发给 Main · 仅本项目</label>
      <textarea id="adjust-text" class="adjust-draft" data-draft="main" placeholder="写下想调整的目标或团队安排">${escape(state.drafts.main)}</textarea>
      <label for="change">拟调整事项</label>
      <select id="change" class="model-select">
        <option value="">交给 Main 评估</option>
        <option value="汇总频率：每周改为每两周" ${state.change ? 'selected' : ''}>汇总频率：每周改为每两周</option>
      </select>
      ${state.attach ? `<div class="split"><span>附带 ${targetName(state.attach)} · ${members[state.attach].task}</span>${button('detach', '移除引用')}</div>` : ''}
      ${!canChat() ? `<p class="warn">${reasonMain()}</p>` : ''}
      <div class="actions"><button type="submit" class="tt-act primary">预览影响</button></div>
    </form>`
}
function confirm(title, detail, callback, danger = false) {
  returnFocus = document.activeElement
  pendingConfirmation = callback
  dialog.innerHTML = `<h2 id="confirm-title">${title}</h2><p>${detail}</p><form class="actions" method="dialog">
    <button value="cancel" autofocus class="tt-act">取消</button>
    <button value="ok" class="tt-act ${danger ? 'danger' : 'primary'}">确认</button>
  </form>`
  dialog.returnValue = ''
  dialog.showModal()
}
dialog.addEventListener('close', () => {
  const callback = pendingConfirmation
  pendingConfirmation = null
  if (dialog.returnValue === 'ok') callback?.()
  else if (returnFocus?.isConnected) returnFocus.focus()
})

function operation(key) {
  const [action, id] = key.split(':')
  const m = members[id]
  switch (action) {
    case 'dispatch': {
      if (state.teamWork) return
      const pause = !state.dispatch
      confirm(pause ? '暂停新派发？' : '恢复派发？', pause ? '新工作和受管唤醒会等待准入。已运行任务可以结算。' : '重新开放派发。各任务按当前准入条件处理。', () => {
        state.dispatch = pause
        done(pause ? '派发已暂停' : '派发已开放')
      })
      break
    }
    case 'team-work':
      if (state.teamWork === 'paused') {
        confirm('恢复团队工作？', '宿主会从暂停快照中续接符合条件的任务，并恢复被打断且获准的 Main 回合。', () => {
          state.teamWork = 'resuming'
          done('正在恢复团队工作')
          setTimeout(() => {
            state.teamWork = ''
            state.dispatch = state.dispatchBeforeWork
            for (const target of state.teamTargets) {
              const item = members[target]
              if (!item.retired && !item.paused && item.result === '已停止') item.result = '运行中'
            }
            state.teamTargets = []
            done('团队工作恢复回执已取得')
          }, 500)
        })
      } else if (!state.teamWork) {
        const targets = Object.keys(members).filter(target => members[target].result === '运行中')
        const unsettled = Object.keys(members).filter(target => unknown(members[target]))
        const affected = ['Main', ...targets.map(targetName)]
        confirm('停止并暂停团队工作？', `将关闭派发并请求停止 ${affected.join('、')}。${unsettled.length ? '待核对结果也会阻止恢复。' : ''}`, () => {
          state.teamTargets = targets
          state.dispatchBeforeWork = state.dispatch
          state.teamWork = 'stopping'
          state.dispatch = true
          for (const target of targets) members[target].result = '正在停止'
          done('已提交停止请求')
          setTimeout(() => {
            for (const target of targets) members[target].result = '已停止'
            state.teamWork = unsettled.some(target => unknown(members[target])) ? 'blocked' : 'paused'
            done(state.teamWork === 'blocked' ? '团队停止待确认' : '团队工作已暂停')
          }, 500)
        }, true)
      }
      break
    case 'stop':
      if (m.result !== '运行中') return
      confirm('停止当前任务？', `只请求停止「${m.task}」第 ${m.round} 轮。等待停止回执期间保留任务绑定。`, () => {
        m.result = '正在停止'
        done('已请求停止当前任务')
        setTimeout(() => {
          if (m.result !== '正在停止') return
          m.result = '已停止'
          done('已取得任务停止回执')
        }, 650)
      }, true)
      break
    case 'reconcile':
      confirm('检查执行状态？', `按当前轮次核对「${m.task}」的宿主凭据。证据不足时继续等待对账。`, () => {
        if (m.result === '正在停止') {
          done('停止凭据尚未读回')
        } else if (!m.reconcileChecked) {
          m.reconcileChecked = true
          done('外部操作结果仍待确认，恢复继续受限')
        } else {
          m.result = '已停止'
          m.session = 'ready'
          if (state.teamWork === 'blocked' && !Object.values(members).some(unknown)) state.teamWork = 'paused'
          done('对账回执已确认停止及结果')
        }
      })
      break
    case 'retire':
      if (!m.retired && (taskActive(m) || unknown(m) || m.session === 'missing')) return
      confirm(m.retired ? '恢复成员资格？' : '退出成员？', m.retired ? `${m.name} 将回到在队名单。接单与会话仍按各自状态判断。` : `${m.name} 将退出在队名单。任务、原身份和记录保留。`, () => {
        m.retired = !m.retired
        done(m.retired ? '已移至历史成员' : '成员资格已恢复')
      }, !m.retired)
      break
    case 'continue':
      if (!memberCanWork(m) || m.result !== '已停止') return
      confirm('继续此任务？', `宿主将复核「${m.task}」和当前模型准入，再受理下一次执行。`, () => {
        m.result = '运行中'
        done('继续请求已受理')
      })
      break
  }
}
function done(text) {
  render()
  announce(text)
}
function recipient(key) {
  if (phone()) go('conversation', { recipient: key })
  else {
    Object.assign(state, { recipient: key, page: '' })
    render({ focus: true })
  }
}
function send(key, text) {
  if (key === 'main' && !canChat()) return announce(reasonMain())
  state.messages[key].push({ text, receipt: '已提交' })
  if (key === 'main') state.attach = ''
  state.drafts[key] = ''
  done(key === 'main' ? '已提交给 Main，等待处理' : '已提交到团队群聊')
}

app.addEventListener('click', event => {
  const control = event.target.closest('[data-action]')
  if (!control || control.disabled) return
  const { action, key } = control.dataset
  if (['back', 'tab', 'destination', 'recipient', 'manage', 'model', 'task', 'pane', 'adjust'].includes(action)) notice.textContent = ''
  switch (action) {
    case 'back': goBack(); break
    case 'tab':
      Object.assign(state, { tab: key, page: '', pane: '' })
      render({ focus: true })
      break
    case 'destination':
      Object.assign(state, { destination: key, page: '', pane: '' })
      render({ focus: true })
      break
    case 'tone':
      root.dataset.tone = root.dataset.tone === 'light' ? 'dark' : 'light'
      render()
      break
    case 'recipient': recipient(key); break
    case 'manage': go('manage', { selected: key || (members[state.recipient] ? state.recipient : state.selected) }); break
    case 'model': go('model', { model: key }); break
    case 'task':
      if (phone()) go('task', { task: key })
      else {
        Object.assign(state, { task: key, tab: 'team', pane: 'tasks' })
        render()
        app.querySelector('.side button')?.focus({ preventScroll: true })
      }
      break
    case 'pane':
      if (phone()) go(key === 'collab' ? 'collab' : 'task', key === 'tasks' ? { task: '' } : {})
      else {
        if (state.pane !== 'tasks' && key === 'tasks') state.task = ''
        state.pane = key
        render()
      }
      break
    case 'close-pane':
      state.pane = ''
      render()
      app.querySelector('.team-bar [data-action="pane"]')?.focus()
      break
    case 'pane-list': state.task = ''; render(); break
    case 'office': state.office = !state.office; render(); break
    case 'adjust': go('adjust', { preview: null }); break
    case 'edit-preview': state.preview = null; render({ focus: true }); break
    case 'submit-preview': {
      const preview = state.preview
      if (!preview || !canChat() || preview.revision !== state.revision || (preview.attach && members[preview.attach].retired)) {
        state.preview = null
        done('接收条件已变化。草稿已保留，请重新预览。')
        break
      }
      state.preview = null
      state.change = ''
      send('main', [preview.text, preview.change, preview.attach ? targetName(preview.attach) + ' · ' + members[preview.attach].task : ''].filter(Boolean).join('\n'))
      if (phone()) go('conversation', { recipient: 'main', tab: 'team' })
      else {
        Object.assign(state, { page: '', recipient: 'main', tab: 'team' })
        render({ focus: true })
      }
      break
    }
    case 'explain':
      confirm('向 Main 说明？', `将附上 ${targetName(key)} 和「${members[key].task}」供确认。进入 Main 后仍可移除引用。`, () => {
        state.attach = key
        recipient('main')
      })
      break
    case 'detach': state.attach = ''; render(); break
    case 'read': announce('已重新读取任务详情。原会话 ' + sessions[members[key].session][0]); break
    case 'session':
      if (['live', 'restored'].includes(members[key].session)) go('session', { selected: key })
      break
    case 'operation': operation(key); break
    case 'model-receipt': {
      const pending = state.models[key]
      if (pending?.state !== 'pending') break
      const model = configuration[key]
      model.route = pending.route
      model.mode = pending.mode
      pending.state = 'applied'
      done('已取得模型应用回执')
      break
    }
  }
})
app.addEventListener('change', ({ target }) => {
  if (target.id === 'manage-target') { state.selected = target.value; render() }
  if (target.id === 'change') state.change = target.value
  if (target.id === 'model-inherit') {
    const select = document.getElementById('route-select')
    select.disabled = target.checked
    if (target.checked) select.value = 'free'
    state.modelDrafts[state.model] = { route: select.value, inherit: target.checked }
  }
  if (target.id === 'route-select') state.modelDrafts[state.model] = { route: target.value, inherit: false }
})
app.addEventListener('input', ({ target }) => {
  if (target.dataset.draft) state.drafts[target.dataset.draft] = target.value
})
app.addEventListener('submit', event => {
  event.preventDefault()
  switch (event.target.dataset.form) {
    case 'chat': {
      const key = event.target.dataset.recipient
      const input = event.target.querySelector('textarea')
      const activeChat = state.tab === 'team' && ['group', 'main'].includes(key) &&
        state.recipient === key && (!state.page || state.page === 'conversation')
      if (!activeChat || input.dataset.draft !== key) return announce('接收方已变化。草稿已保留。')
      const text = input.value.trim()
      if (!text) return announce('请输入消息')
      if (key === 'main' && state.attach) {
        const id = state.attach
        confirm('确认发给 Main？', `仅本项目。将附带 ${targetName(id)} 与「${members[id].task}」。`, () => {
          if (state.recipient !== key || state.attach !== id || members[id].retired) {
            return announce('接收方或引用已变化。草稿已保留。')
          }
          send(key, text + '\n' + targetName(id) + ' · ' + members[id].task)
        })
      } else send(key, text)
      break
    }
    case 'adjust': {
      const text = state.drafts.main?.trim()
      if (!text && !state.change) return announce('请填写说明或选择拟调整事项')
      state.preview = { text: text || '', change: state.change, attach: state.attach, revision: state.revision }
      render({ focus: true })
      break
    }
    case 'model': {
      const id = state.model
      const inherit = document.querySelector('#model-inherit')?.checked
      const route = document.querySelector('#route-select').value
      if (!routes[route] || routes[route].blocked) return announce('费用未知的路由暂不可选')
      const name = id === 'review' ? 'Main 审查模型' : targetName(id)
      confirm(`为 ${name} 选用模型？`, `${routes[route].name} · ${routes[route].cost}。本次选择仅走免费通道，宿主仍需核验。`, () => {
        delete state.modelDrafts[id]
        state.models[id] = { route, mode: inherit ? '继承团队默认' : '独立设置', state: 'pending' }
        done('模型选择已提交，等待回执')
      })
      break
    }
  }
})
const pointer = matchMedia('(pointer: coarse)')
const updateLayout = () => {
  const width = root.clientWidth
  const size = width < 600 ? 'compact' : width < 905 ? 'medium' : width < 1280 ? 'expanded' : 'large'
  if (root.dataset.size === size && root.dataset.pointer) return
  root.dataset.size = size
  root.dataset.pointer = pointer.matches ? 'coarse' : 'fine'
  render()
}
pointer.addEventListener('change', () => { root.dataset.pointer = pointer.matches ? 'coarse' : 'fine' })
new ResizeObserver(updateLayout).observe(root)
updateLayout()
