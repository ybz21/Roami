const members = {
  x: { executor: 'claude', name: 'X维护', duty: '维护 X 内容与发布记录', task: '核对 X 发布记录', result: '已验收', session: 'missing', round: '53', artifact: { label: 'X 发布核对记录', file: 'x-review.txt', receipt: 'x-acceptance-receipt.json' } },
  b: { executor: 'claude', name: 'B站维护', duty: '维护 B 站投稿与动态', task: '核对投稿清单', result: '已验收', session: 'live', round: '57', artifact: { label: 'B站投稿核对记录', file: 'b-review.txt', receipt: 'b-acceptance-receipt.json' } },
  c: { executor: 'codex', name: '评论运营', duty: '整理评论与待回复事项', task: '整理待回复评论', result: '执行中', session: 'live', round: '16' },
  d: { executor: 'claude', name: '数据分析', duty: '汇总各渠道的公开指标', task: '汇总本周渠道数据', result: '等待回复或验收', unsettled: true, session: 'live', round: '21' },
  r: { executor: 'claude', name: '资料校对', duty: '校对上轮公开资料', task: '校对上轮资料', result: '已验收', session: 'missing', round: '4', retired: true },
}
const project = { name: 'Roami 宣传', version: 12, baseline: '每周汇总 X 与 B 站表现' }
const projectWork = { name: '本项目', task: '准备下轮发布核对', result: '准备中', round: '3' }
const archivedWork = {
  'b-round-54': { owner: 'b', name: 'B站维护', task: '核对上轮投稿与动态', result: '已验收', round: '54' },
}
const memberSections = [['settings', '设置'], ['artifacts', '产物'], ['tasks', '任务']]
const clientCommand = {
  kind: 'local-command', source: 'Claude Code', name: '/model', time: '10:11',
  output: 'Current model: OKR 免费运行',
  caveat: '<local-command-caveat>This command ran locally in Claude Code. Its output was shown to the user and stored for context.</local-command-caveat>',
}
const mainTranscript = [
  { kind: 'chat', author: 'Main', text: '我先核对本周的渠道资料，项目变更等你确认。' },
  clientCommand,
  { kind: 'chat', author: '你', text: '请把这个标签当成普通正文：<local-command-caveat>保留这一段示例文字。</local-command-caveat>' },
]
const main = { id: 'main', name: 'Main', duty: '协调项目目标与成员任务', executor: 'claude' }
const executors = { claude: 'Claude Code', codex: 'Codex', native: 'Roami' }
const routes = {
  free: { name: 'OKR 免费运行', cost: 'Free · 目录确认有免费路径' },
  spare: { name: '备用免费路由', cost: 'Free · 目录确认有免费路径' },
  fast: { name: '快速聚合路由', cost: '费用未知', blocked: true },
}
const configuration = {
  main: { route: 'free', actual: '渠道 A · Sonnet', actualRound: '上一回合', cost: '免费已核验' },
  review: { route: 'free' },
  x: { route: 'free' },
  b: { route: 'free', actual: '渠道 B · Sonnet', actualRound: '第 57 轮', cost: '费用未知' },
  c: { route: 'fast' },
  d: { route: 'free', actual: '渠道 A · Sonnet', actualRound: '第 21 轮', cost: '费用未知' },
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
  tab: 'team', recipient: 'group', page: '', selected: 'main', model: '', task: '', workspaceTask: '', workspace: 'office', rightOpen: true, manage: '', manageBack: '', taskReturn: null, managedMember: '', memberTab: 'settings', directoryMenu: '',
  teamName: 'Roami宣传执行', teamNameDraft: null, dispatch: false, teamWork: '', pause: null, mainTurn: 'idle', history: [], drafts: {}, messages: {}, chatScroll: {}, files: {}, sessionEffort: { main: '高' },
  attach: '', change: '', preview: null, revision: project.version, models: {}, modelDrafts: {}, addDraft: { executor: 'claude' }, addError: '', nextId: 1, retiredOpen: false, commandExpanded: false, destination: 'project',
}
const root = document.documentElement
const app = document.querySelector('#app')
const dialog = document.querySelector('#confirm')
const notice = document.querySelector('#notice')
let timer
let pendingConfirmation
let returnFocus
const phone = () => layout.phone
const escape = (value = '') => String(value).replace(/[&<>"']/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[char])
const icon = name => `<svg aria-hidden="true"><use href="#icon-${name}"></use></svg>`
const button = (action, label, opts = {}) => {
  const { key = '', glyph, tone = '', only = false, disabled = false, current = false, expanded, id = '' } = opts
  return `<button type="button" class="${only ? 'icon-btn' : 'tt-act'} ${tone}" data-action="${action}" data-key="${key}" ${only ? `aria-label="${label}"` : ''} ${id ? `id="${id}"` : ''} ${expanded === undefined ? '' : `aria-expanded="${expanded}"`} ${disabled ? 'disabled' : ''} ${current ? 'aria-current="page"' : ''}>${glyph ? icon(glyph) : ''}${only ? '' : label}</button>`
}
const back = (label = '返回') => button('back', label, { glyph: 'Back', only: true })
const status = (text, tone = '') => `<span class="status ${tone}">${text}</span>`
const resultTone = member => ['已验收', '执行中'].includes(member.result) ? 'ok' : ['等待回复或验收', '结果待确认', '正在停止'].includes(member.result) ? 'warn' : 'muted'
const targetName = id => members[id]?.name || main.name
const workItem = id => id === 'project-work' ? projectWork : members[id] || archivedWork[id]
const workItems = () => [...Object.entries(members).filter(([, member]) => member.task), ['project-work', projectWork]]
const memberWorkItems = id => [
  ...(id === 'main' ? [['project-work', projectWork]] : members[id]?.task ? [[id, members[id]]] : []),
  ...Object.entries(archivedWork).filter(([, work]) => work.owner === id),
]
const canOpenSession = member => !member?.retired && ['live', 'restored'].includes(member?.session)
const agentSettingsName = id => escape(targetName(id)) + ' 设置'
const directoryAnchor = row => row?.querySelector('[data-action="member-settings"]') || row?.querySelector('.thread-select')
const taskLink = (id, label = '查看任务与产物', tone = '') => button('task', escape(label), { key: id, glyph: 'Checklist', tone })
const artifactLink = (file, label) => `<a class="artifact" href="assets/${file}" target="_blank" rel="noopener">${icon('FileText')}${label}${icon('OpenIn')}</a>`
const artifact = output => artifactLink(output.file, output.label)
const receipt = output => artifactLink(output.receipt, '查看原始验收凭据')
const block = (title, html) => `<section class="block"><h3>${title}</h3>${html}</section>`
const fact = (label, value) => `<div><dt>${label}</dt><dd>${value}</dd></div>`
const memberCanWork = member => !member.retired && !member.paused && !state.dispatch
const rosterState = member => member.retired ? '已退出' : '在队'
const dispatchState = member => member.retired ? '已移出' : member.paused ? '接单已暂停（演示）' : state.dispatch ? '团队暂停派发' : '允许接单'
const workControlLabel = () => ({ stopping: '团队工作正在停止', blocked: '团队停止待确认', paused: '团队工作已暂停', resuming: '团队工作已暂停' }[state.teamWork])
const teamDispatch = () => workControlLabel() || state.dispatch ? status(workControlLabel() || '派发已暂停', 'warn') : status('派发开放', 'ok')
const taskActive = member => ['准备中', '执行中', '正在停止'].includes(member.result)
const unknown = member => Boolean(member.unsettled) || member.result === '结果待确认'
const canChat = () => !state.teamWork
const reasonMain = () => (workControlLabel() || '团队对话暂不可用') + '。草稿已保留。'
const scope = key => key === 'group' ? '发到团队群聊' : key === 'main' ? '发给 Main · 本项目' : '发给 ' + targetName(key)
const viewingTeamDetail = () => ['session', 'adjust'].includes(state.page)
const chatOpen = key => state.destination === 'project' && state.tab === 'team' &&
  ['', 'conversation'].includes(state.page) && state.recipient === key
function deliveryBlock(key) {
  if (key === 'group') return ''
  if (!canChat()) return reasonMain()
  if (key === 'main') return ''
  const member = members[key]
  if (!member || member.retired) return '历史对话仅供查看。'
  if (!member.task) return '分配任务后可在这里补充。'
  if (member.paused) return '该成员已暂停接单（演示）。恢复接单后可发送，草稿已保留。'
  if (!canOpenSession(member)) return '原工作会话暂不可用。可以先查看任务记录。'
  return ''
}
const focusHeading = () => (app.querySelector('.route h2, .chat-header h2') || app.querySelector('.tt-pagehead h1'))?.focus({ preventScroll: true })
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
  const selection = oldFocus instanceof HTMLTextAreaElement ? [oldFocus.selectionStart, oldFocus.selectionEnd, oldFocus.selectionDirection] : null
  const scroll = {}
  for (const el of app.querySelectorAll('[data-scroll]')) {
    if (el.dataset.chatScroll) state.chatScroll[el.dataset.chatScroll] = el.scrollTop
    else scroll[el.dataset.scroll] = el.scrollTop
  }
  const previousStage = app.querySelector('.swarm-stage')
  app.innerHTML = shell()
  studio.mount(app.querySelector('.swarm-stage'), previousStage, officeNodes(), state.selected, selectMember)
  mountComposer()
  for (const el of app.querySelectorAll('[data-scroll]')) {
    el.scrollTop = el.dataset.chatScroll ? state.chatScroll[el.dataset.chatScroll] ?? el.scrollHeight : scroll[el.dataset.scroll] ?? 0
  }
  positionDirectoryMenu()
  if (!dialog.open) {
    const next = active ? [...app.querySelectorAll('[data-action]')].find(el => el.dataset.action === active && el.dataset.key === activeKey) : activeId && document.getElementById(activeId)
    if (focus) focusHeading()
    else if (next && !next.disabled) {
      next.focus({ preventScroll: true })
      if (selection && next instanceof HTMLTextAreaElement) next.setSelectionRange(...selection)
    }
  }
}
function go(page, changes = {}) {
  state.directoryMenu = ''
  const rosterTop = app.querySelector('.roster')?.scrollTop
  const directoryTop = app.querySelector('.directory')?.scrollTop
  const memberTop = app.querySelector('.member-tab-panel:not([hidden])')?.scrollTop
  state.history.push({
    page: state.page, tab: state.tab, recipient: state.recipient, managedMember: state.managedMember,
    destination: state.destination, task: state.task, model: state.model, memberTab: state.memberTab, memberTop, rosterTop, directoryTop,
  })
  Object.assign(state, changes, { page })
  if (location.protocol !== 'file:') history.pushState({ design: true }, '')
  render({ focus: true })
}
function goBack() {
  if (state.history.length && location.protocol !== 'file:') history.back()
  else restorePage()
}
function restorePage() {
  const { page: from, task: fromTask } = state
  const previous = state.history.pop()
  const { rosterTop, directoryTop, memberTop, ...view } = previous || {}
  if (previous) Object.assign(state, view)
  else Object.assign(state, { page: '', tab: 'team', destination: 'project' })
  render({ focus: true })
  const roster = app.querySelector('.roster')
  if (roster && rosterTop !== undefined) roster.scrollTop = rosterTop
  const directory = app.querySelector('.directory')
  if (directory && directoryTop !== undefined) directory.scrollTop = directoryTop
  if (from === 'task' && state.page === 'member-settings') restoreMemberTask(fromTask, memberTop)
  if (from === 'office') app.querySelector('#member-' + state.selected)?.scrollIntoView({ block: 'nearest' })
}
window.addEventListener('popstate', restorePage)

function shell() {
  const subpage = phone() && state.page
  return `<div class="shell">${subpage ? routePage() : `
    <header class="tt-pagehead">
      ${state.destination === 'project' ? `<a class="icon-btn" href="index.html" aria-label="设计概览">${icon('Back')}</a>` : ''}
      <h1 class="clip" tabindex="-1">${state.destination === 'project' ? project.name + ' · OKR' : navName(state.destination)}</h1>
      <div class="acts">${state.destination === 'project' ? button('adjust', '聊天调整', { glyph: 'Pencil' }) : ''}<span class="demo desktop-only">交互示例</span>${button('tone', root.dataset.theme === 'light' ? '深色' : '浅色', { tone: 'desktop-only' })}</div>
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
    settings: button('tone', root.dataset.theme === 'light' ? '切换深色' : '切换浅色'),
  }
  return `<main class="content scroll" data-scroll="destination">${content[state.destination]}</main>`
}
function directoryTools() {
  return button('add', '添加成员', { glyph: 'Plus', only: true }) +
    button('manage-open', '团队设置', { glyph: 'Gear', only: true })
}

function team() {
  return `<div class="management" data-workspace="${state.manage ? 'manage' : state.rightOpen ? 'open' : 'closed'}">
    ${phone() ? '' : `<aside class="directory-pane">
      <header class="bar team-pane-head"><h2>对话</h2><div class="acts">${directoryTools()}</div></header>
      ${directory()}
    </aside>`}
    <main class="management-content">${viewingTeamDetail() ? routePage() : conversation()}</main>
    ${phone() ? '' : state.manage ? managementPanel() : state.rightOpen ? workbench() : ''}
  </div>`
}

function directory() {
  const active = Object.entries(members).filter(([, member]) => !member.retired)
  const retired = Object.entries(members).filter(([, member]) => member.retired)
  const row = (id, label, hint) => `<div class="thread-row" data-thread="${id}">
    <button type="button" class="thread-select" data-action="open-chat" data-key="${id}" aria-pressed="${state.recipient === id}"><strong>${escape(label)}</strong><small>${hint}</small></button>
    ${id === 'group' ? '' : button('member-settings', agentSettingsName(id), { key: id, glyph: 'Gear', only: true })}
    ${state.directoryMenu === id ? directoryMenu(id) : ''}
  </div>`
  return `<nav class="directory scroll" aria-label="对话列表" data-scroll="directory">
    ${row('group', '群聊', '团队共享讨论')}${row('main', 'Main', '项目负责人')}
    <h3>成员</h3>
    ${active.map(([id, member]) => row(id, member.name, escape(member.result))).join('')}
    ${retired.length ? `<details class="directory-history" id="thread-history" ${state.historyOpen ? 'open' : ''}><summary>历史成员（${retired.length}）</summary>
      ${retired.map(([id, member]) => row(id, member.name, '已移出')).join('')}</details>` : ''}
  </nav>`
}

function directoryMenu(id) {
  const member = members[id]
  return `<div class="directory-menu chat-menu-items" aria-label="${id === 'group' ? '群聊操作' : escape(targetName(id)) + ' 的操作'}">
    ${id === 'group' ? button('open-tasks', '查看团队任务', { glyph: 'Checklist' }) :
      (id === 'main' || canOpenSession(member) ? button('session', '打开工作会话', { key: id, glyph: 'Terminal' }) : '') +
      button('member-settings', agentSettingsName(id), { key: id, glyph: 'Gear' }) +
      (member?.task ? taskLink(id, '查看任务') : '')}
  </div>`
}

function positionDirectoryMenu() {
  const menu = app.querySelector('.directory-menu')
  if (!menu) return
  const trigger = directoryAnchor(menu.closest('[data-thread]'))
  const anchor = trigger.getBoundingClientRect()
  const directory = menu.closest('.directory').getBoundingClientRect()
  if (anchor.bottom <= directory.top || anchor.top >= directory.bottom) {
    state.directoryMenu = ''
    menu.remove()
    return
  }
  const bounds = menu.getBoundingClientRect()
  const below = anchor.bottom + bounds.height <= root.clientHeight
  menu.style.left = Math.max(0, Math.min(anchor.right - bounds.width, root.clientWidth - bounds.width)) + 'px'
  menu.style.top = Math.max(0, Math.min(below ? anchor.bottom : anchor.top - bounds.height, root.clientHeight - bounds.height)) + 'px'
}
app.addEventListener('scroll', event => {
  if (state.directoryMenu && event.target.dataset?.scroll === 'directory') positionDirectoryMenu()
}, { capture: true, passive: true })
window.addEventListener('resize', positionDirectoryMenu, { passive: true })

function openManagement(view, id = '') {
  state.directoryMenu = ''
  const context = id ? { managedMember: id, model: id, memberTab: 'settings' } : {}
  if (phone()) {
    go({ members: 'team-admin', settings: 'team-settings', member: 'member-settings', add: 'team-add' }[view], context)
  } else {
    const previous = state.manage
    Object.assign(state, context, { manage: view })
    if (previous !== view) state.manageBack = ['members', 'settings'].includes(previous) ? previous : ''
    render()
    app.querySelector('.team-management h2')?.focus({ preventScroll: true })
  }
}

function managementPanel() {
  const view = state.manage
  const origin = view === 'task' ? state.taskReturn?.view : state.manageBack
  const returnTo = { members: '成员管理', settings: '团队设置', member: state.memberTab === 'tasks' ? '成员任务' : '成员面板', add: '添加成员' }[origin]
  const backControl = returnTo && ['member', 'task', 'add'].includes(view) ? button('manage-return', '返回' + returnTo, { glyph: 'Back', only: true }) : ''
  if (view === 'member') {
    return `<aside class="team-management" aria-label="${escape(targetName(state.managedMember))}">${memberPanel(backControl, button('manage-close', '关闭管理面板', { glyph: 'Close', only: true }))}</aside>`
  }
  const title = { members: '团队管理', settings: '团队设置', add: '添加成员', task: '任务详情' }[view]
  return `<aside class="team-management" aria-label="团队管理">
    <header class="bar subbar team-pane-head">
      ${backControl}
      <h2 class="clip" tabindex="-1">${title}</h2>
      <div class="acts">
        ${['members', 'settings'].includes(view) ? managementTabs(view) : ''}
        ${button('manage-close', '关闭管理面板', { glyph: 'Close', only: true })}
      </div>
    </header>
    <div class="scroll management-body ${view === 'members' ? 'roster' : 'content'}" data-scroll="management-${view}">
      ${{ members: manageView, settings: teamSettingsView, add: addView, task: taskView }[view]()}
    </div>
  </aside>`
}

function managementTabs(view) {
  return `<nav class="tabs" aria-label="团队管理分类">
    ${button('manage-tab', '成员', { key: 'members', tone: 'tab', current: view === 'members' })}
    ${button('manage-tab', '设置', { key: 'settings', tone: 'tab', current: view === 'settings' })}
  </nav>`
}

function workbench() {
  const office = state.workspace === 'office'
  return `<aside class="workbench" aria-label="团队协作与任务">
    <header class="bar office-heading team-pane-head">
      <div class="actions" aria-label="右栏内容">
        ${!office && state.workspaceTask ? button('task-list', '返回任务列表', { glyph: 'Back', only: true }) : ''}
        ${button('workspace-tab', '办公室', { key: 'office', tone: 'tab', current: office })}
        ${button('workspace-tab', '任务', { key: 'tasks', tone: 'tab', current: !office })}
      </div>
      <div class="acts">
        ${office ? button('motion', '动画开启') : ''}
        ${button('workspace-close', '关闭右栏', { glyph: 'Close', only: true })}
      </div>
    </header>
    ${office ? officeView() : `<div class="content scroll" data-scroll="workbench-tasks">
      ${taskView(state.workspaceTask)}
    </div>`}
  </aside>`
}

function officeNodes() {
  const resultStates = { '已验收': 'succeeded', '执行中': 'running', '准备中': 'preparing', '正在停止': 'cancelling', '等待回复或验收': 'waiting_user', '结果待确认': 'blocked' }
  return [{ ...main, main: true, state: state.mainTurn }, ...Object.entries(members).filter(([, member]) => !member.retired)
    .map(([id, member]) => ({ id, name: member.name, executor: member.executor, state: resultStates[member.result] || 'idle' }))]
}

function officeView() {
  return `<section class="swarm-studio" aria-label="团队办公室">
    <div class="swarm-stage">
      <div class="swarm-labels"></div>
      <div class="swarm-scene-fallback" hidden>
        <p role="status">此浏览器无法显示办公室。成员管理仍可使用。</p>
        ${button('office-retry', '重试显示')}
        ${phone() ? back('返回团队管理') : ''}
      </div>
    </div>
    ${phone() ? `<div class="office-members" aria-label="选择成员">
      ${officeNodes().map(node => `<button class="tt-act" type="button" data-action="select-member" data-key="${node.id}" aria-pressed="${node.id === state.selected}">${escape(node.name)}</button>`).join('')}
    </div>
    <div class="bar office-footer">${button('office-manage', '打开 ' + escape(targetName(state.selected)) + ' 对话')}</div>` :
      `<div class="bar office-footer"><span class="muted">已选中</span><strong>${escape(targetName(state.selected))}</strong></div>`}
  </section>`
}

function selectMember(id) {
  if (id !== 'main' && (!members[id] || members[id].retired)) return
  state.selected = id
  if (phone() && state.page === 'office') render()
  else openConversation(id)
}

function openConversation(id) {
  if (id !== 'group') state.selected = id
  state.directoryMenu = ''
  if (phone() && state.page === 'directory') {
    state.history.at(-1).recipient = id
    goBack()
    return
  }
  if (state.page === 'conversation' && state.recipient === id) return render()
  go('conversation', { recipient: id })
}

function conversation() {
  const id = state.recipient
  const group = id === 'group'
  const member = id === 'main' ? main : members[id]
  const title = group ? '群聊' : escape(member.name)
  return `<header class="bar subbar chat-header team-pane-head">
    ${phone() && state.page ? back(escape(returnLabel())) : ''}
    <h2 class="clip" tabindex="-1">${title}</h2>
    ${!group ? `<small class="chat-executor" data-executor="${member.executor}" title="${executors[member.executor]}">
      ${member.executor === 'native' ? executors.native : `<span role="img" aria-label="${executors[member.executor]}">${icon(member.executor)}</span>`}
    </small>` : ''}
    <div class="acts">
      ${phone() ? button('directory', '对话列表', { glyph: 'Reply', only: true }) +
        (!state.page ? button('office', '协作', { glyph: 'PanelRight', only: true }) : '') + directoryTools() :
        workspaceEntry()}
      ${!phone() && (id === 'main' || canOpenSession(member)) ? button('session', '打开工作会话', { key: id, glyph: 'Terminal' }) : ''}
      ${!group || (phone() && state.page) ? conversationMenu(id, member) : ''}
    </div>
  </header>
  ${thread(id)}`
}

function workspaceEntry() {
  return !state.rightOpen || state.manage ? button('workspace-open', '协作', { glyph: 'PanelRight', only: true }) : ''
}

function conversationMenu(id, member) {
  return `<details class="chat-menu">
    <summary class="icon-btn" aria-label="更多对话操作">${icon('More')}</summary>
    <div class="chat-menu-items">
      ${phone() && (id === 'main' || canOpenSession(member)) ? button('session', '打开工作会话', { key: id, glyph: 'Terminal' }) : ''}
      ${id === 'group' ? '' : button('member-settings', agentSettingsName(id), { key: id, glyph: 'Gear' })}
      ${member?.task ? taskLink(id, '查看任务') : ''}
      ${phone() && state.page ? button('office', '协作', { glyph: 'PanelRight' }) : ''}
    </div>
  </details>`
}

function memberSessionActions(id) {
  const member = members[id]
  if (!member) return ''
  if (member.retired) return block('原会话', `<p class="muted">成员已移出，可查看任务记录。</p>
    <div class="actions">${button('explain', '向 Main 说明', { key: id, glyph: 'Reply' })}</div>`)
  const reason = sessions[member.session][1]
  const available = canOpenSession(member)
  return block('原会话', `<p class="muted">${reason}</p>
    <div class="actions">${available ? button('session', '打开原会话', { key: id, glyph: 'Terminal' }) :
      button('read', '重试读取', { key: id, glyph: 'Refresh' })}
      ${member.session === 'ready' ? button('operation', '恢复原会话', { key: 'restore:' + id, disabled: true }) : ''}
      ${button('explain', '向 Main 说明', { key: id, glyph: 'Reply' })}</div>
    ${!available && member.session !== 'ready' ? `<details class="record"><summary>查看恢复条件</summary><p class="muted">${unknown(member) ? '宿主须确认停止及执行结果。未决外部操作会继续阻止恢复和重放。' : '同一原对话、任务归属、工作区和停止凭据核对通过后，才能请求宿主恢复。'}</p></details>` : ''}`)
}
function thread(key) {
  const group = key === 'group'
  const mainChat = key === 'main'
  const member = members[key]
  const seed = group ? message('Main', '本周各渠道核对结果请附到对应任务。', 'Bot') +
    message('X维护', '第 53 轮的发布核对记录已附在任务里。', 'Bot') : mainChat ?
    mainTranscript.map(entry => entry.kind === 'local-command' ? commandRecord(entry) : message(entry.author, entry.text, entry.author === '你' ? 'User' : 'Bot')).join('') :
    member.task ? message(member.name, member.artifact ? '核对记录已附在本轮任务中。' : '这是「' + member.task + '」的对话记录。', 'Bot') : ''
  const reason = deliveryBlock(key)
  return `<div class="thread">
    <div class="content scroll conversation-log" data-scroll="chat-${key}" data-chat-scroll="${key}">
      <div class="chat-messages conversation-transcript">${seed}
      ${(state.messages[key] || []).map(item => message('你', item.text, 'User', item.receipt, item.files)).join('')}
      ${!group && !mainChat && reason && member.task ? `<div class="chat-context">${taskLink(key, '查看任务')}</div>` : ''}</div>
    </div>
    ${mainChat && state.attach ? `<div class="bar composer-reference"><small class="muted">附带 ${escape(targetName(state.attach))} · ${escape(members[state.attach].task)}</small>${button('detach', '移除引用')}</div>` : ''}
    <div class="conversation-composer-dock" data-composer="${key}"></div>
  </div>`
}

function mountComposer() {
  const node = app.querySelector('[data-composer]')
  if (!node) return window.RoamiConversation.mount(null)
  const key = node.dataset.composer
  const model = configuration[key]
  window.RoamiConversation.mount(node, {
    key, light: root.dataset.theme === 'light', value: state.drafts[key] || '', files: state.files[key] || [],
    model: (key === 'main' || canOpenSession(members[key])) && model?.route ? routes[model.route].name : '', effort: state.sessionEffort[key],
    label: scope(key), placeholder: key === 'group' ? '发到团队群聊…' : '给 ' + targetName(key) + ' 发消息…',
    sendLabel: key === 'group' ? '发送到群聊' : '发送给 ' + targetName(key), blocked: deliveryBlock(key),
    onChange: text => { state.drafts[key] = text },
    onFiles: files => { state.files[key] = files },
    onSend: () => submitChat(key),
    onModel: () => {
      const record = app.querySelector('#local-model-record')
      if (record) {
        record.open = true
        record.scrollIntoView({ block: 'nearest' })
      } else announce('样例 · 当前会话模型为 ' + routes[model.route].name)
    },
    onEffort: effort => { state.sessionEffort[key] = effort },
    onVoice: () => announce('独立预览使用文本输入。'),
  })
}

function commandRecord(entry) {
  return `<details class="client-record" id="local-model-record" ${state.commandExpanded ? 'open' : ''}>
    <summary>${icon('Terminal')}<code>${escape(entry.name)}</code><span>本地执行 · 查看会话模型</span><time>${entry.time}</time></summary>
    <div class="command-detail">
      <p>${escape(entry.source)} · 本地执行记录</p>
      <pre>${escape(entry.output)}</pre>
      <details><summary>客户端原始记录</summary><pre>${escape(entry.caveat)}</pre></details>
    </div>
  </details>`
}

function message(author, text, glyph, receipt = '', files = []) {
  return `<article class="message cc-msg" data-author="${glyph === 'User' ? 'user' : 'agent'}">
    <div class="conversation-message-prose">${glyph !== 'User' ? `<strong>${escape(author)}</strong>` : ''}
      ${text ? `<p>${escape(text)}</p>` : ''}
      ${files.map(file => `<span class="message-file">${icon('FileText')}${escape(file)}</span>`).join('')}
    </div>${receipt ? `<small class="conversation-message-footer muted">${receipt}</small>` : ''}
  </article>`
}

function projectTab() {
  if (state.page === 'adjust') return routePage()
  const views = {
    okr: `<section class="block"><h2>宣传目标</h2><p>让用户了解 Roami 的团队协作能力。</p></section>${configurationBaseline(state.revision)}`,
    dashboard: block('渠道回看', '<p class="muted">从已验收的任务查看公开指标来源。</p>' + taskLink('x')),
    memory: block('协作约定', '<p>把公开指标来源附在相应任务中。</p>'),
    files: block('项目文件', [members.x, members.b].map(member => artifact(member.artifact)).join(' ')),
  }
  return `<main class="content scroll" data-scroll="project-${state.tab}"><div class="readable">${views[state.tab]}</div></main>`
}
function routePage() {
  if (state.page === 'office') return `<section class="route office-route"><header class="bar subbar">${back(escape(returnLabel()))}<h2 class="clip" tabindex="-1">办公室</h2><div class="acts">${button('open-tasks', '任务', { glyph: 'Checklist', only: true })}${button('motion', '动画开启')}</div></header><div class="scroll office-scroll" data-scroll="office">${officeView()}</div></section>`
  if (state.page === 'conversation') return `<section class="route">${conversation()}</section>`
  if (state.page === 'member-settings') return `<section class="route member-route">${memberPanel(back(escape(returnLabel())))}</section>`
  const title = { directory: '对话列表', 'team-admin': '团队管理', adjust: '聊天调整', task: '任务与产物', session: escape(targetName(state.recipient)) + ' · 工作会话', 'team-settings': '团队设置', 'team-add': '添加成员' }[state.page]
  return `<section class="route"><header class="bar subbar team-pane-head">${back(escape(returnLabel()))}<h2 class="clip" tabindex="-1">${title}</h2>
    ${state.page === 'directory' ? `<div class="acts">${directoryTools()}</div>` :
      !phone() && state.tab === 'team' && workspaceEntry() ? `<div class="acts">${workspaceEntry()}</div>` : ''}</header>
    ${state.page === 'team-admin' ? managementTabs('members') : state.page === 'team-settings' && phone() ? managementTabs('settings') : ''}
    ${state.page === 'directory' ? directory() : `<div class="content scroll ${state.page === 'team-admin' ? 'roster' : ''}" data-scroll="page-${state.page}"><div class="readable">
      ${{ adjust: adjustView, task: taskView, session: sessionView, 'team-settings': teamSettingsView, 'team-admin': manageView, 'team-add': addView }[state.page]?.() || ''}
    </div></div>`}
  </section>`
}
function returnLabel() {
  const previous = state.history.at(-1)
  if (previous?.page === 'member-settings' && previous.memberTab === 'tasks') return '返回成员任务'
  if (previous?.page === 'task' && previous.task) return '返回任务详情'
  if (previous?.page === 'conversation') return previous.recipient === 'group' ? '返回群聊' : '返回 ' + targetName(previous.recipient) + ' 对话'
  const page = { directory: '对话列表', 'team-admin': '团队管理', office: '协作', task: '任务列表', 'team-settings': '团队设置', 'member-settings': '智能体设置', 'team-add': '添加成员', adjust: '聊天调整' }[previous?.page]
  return '返回' + (page || (previous?.tab === 'team' ? '对话' : '项目'))
}
function taskList(items, memberScope = false) {
  return `<ul class="task-list">${items.map(([key, work]) => `<li><button type="button" class="list-button" data-action="task" data-key="${key}"><span><strong>${escape(work.task)}</strong><small class="muted">${memberScope ? `第 ${work.round} 轮${archivedWork[key] || work.retired ? ' · 历史' : ''}` : escape(work.name)}</small></span>${status(work.result, resultTone(work))}</button></li>`).join('')}</ul>`
}

function taskView(id = state.task) {
  const m = workItem(id)
  if (!m) return taskList(workItems())
  return `<section class="block"><div class="split"><h3>${escape(m.task)}</h3>${status(m.result, resultTone(m))}</div>
    <p class="muted">${escape(m.name)} · 第 ${m.round} 轮${archivedWork[id] || m.retired ? ' · 历史' : ''}</p>
    ${m.artifact ? artifact(m.artifact) :
      `<p class="muted">${unknown(m) ? '宿主已停止输入，外部动作结果待核对。' : '此轮暂无已验收产物。'}</p>`}
    <div class="actions">
      ${['准备中', '执行中'].includes(m.result) ? button('operation', '停止当前任务', { key: 'stop:' + id, tone: 'danger' }) : ''}
      ${unknown(m) || m.result === '正在停止' ? button('operation', m.reconcileChecked ? '读取对账回执' : '检查执行状态', { key: 'reconcile:' + id }) : ''}
      ${m.result === '已停止' && canOpenSession(m) ? button('operation', '继续此任务', { key: 'continue:' + id, disabled: !memberCanWork(m) }) : ''}
    </div>
  </section>
  <details class="record"><summary>执行记录</summary><p class="muted">${m.artifact ? `第 ${m.round} 轮的验收凭据（样例）。` : m.result === '已验收' ? '验收凭据已记录。' : '等待宿主按当前轮次核对执行凭据。'}</p>${m.artifact ? receipt(m.artifact) : ''}</details>
  ${memberSessionActions(id)}`
}
function sessionView() {
  const id = state.recipient
  return `<section class="block session-record"><p class="muted">终端记录仅供查看。任务补充从对话发送。</p>
    <pre>${escape(id === 'main' ? '$ /model\n' + clientCommand.output : '工作会话记录 · ' + (members[id]?.task || '等待分配'))}</pre>
  </section>`
}

function manageView() {
  const active = Object.entries(members).filter(([, member]) => !member.retired)
  const retired = Object.entries(members).filter(([, member]) => member.retired)
  return `<div class="bar roster-heading">
    <p class="muted">${active.length + 1} 位在队成员${retired.length ? ' · ' + retired.length + ' 位已移出' : ''}</p>
  </div>
  <div class="roster-table">
    <div class="roster-columns" aria-hidden="true"><span>成员</span><span>接单与任务</span><span>当前模型</span><span>操作</span></div>
    <ul class="member-rows" aria-label="在队成员">
      ${memberRow('main', main)}
      ${active.map(([id, member]) => memberRow(id, member)).join('')}
    </ul>
  </div>
  ${retired.length ? `<details class="management-details" id="retired" ${state.retiredOpen ? 'open' : ''}>
    <summary>已移出成员（${retired.length}）</summary>
    <ul class="member-rows">${retired.map(([id, member]) => memberRow(id, member)).join('')}</ul>
  </details>` : ''}
  ${retired.length ? '' : '<p class="roster-history muted">移出的成员可在此查看历史和恢复资格。</p>'}`
}

function addView() {
  return `<form class="member-editor form-row" data-form="add">
    <div class="add-fields">
      <label>成员名称<input id="member-name" name="name" class="model-select" value="${escape(state.addDraft.name)}" maxlength="80" required></label>
      <label>职责<input id="member-duty" name="duty" class="model-select" value="${escape(state.addDraft.duty)}" maxlength="200" required></label>
      <label>执行器<select id="member-executor" name="executor" class="model-select">
        ${Object.entries(executors).map(([key, name]) => `<option value="${key}" ${state.addDraft.executor === key ? 'selected' : ''}>${name}</option>`).join('')}
      </select></label>
    </div>
    <p class="muted">添加后可在成员行设置模型，支持范围取决于执行器。</p>
    <p class="warn" id="add-error" role="alert" ${state.addError ? '' : 'hidden'}>${state.addError}</p>
    <div class="actions">${button('add-cancel', '取消')}<button class="tt-act primary" type="submit">确认添加</button></div>
  </form>`
}

function memberRow(id, member) {
  const model = configuration[id]
  const pending = state.models[id]
  const label = escape(member.name)
  const editing = state.model === id || (id === 'main' && state.model === 'review')
  const selected = id === state.selected
  const removeHint = retirementBlock(member, id)
  return `<li class="member-row" data-selected="${selected}" id="member-${id}">
    <div class="member-summary">
      <button type="button" class="member-name" data-action="open-member" data-key="${id}" aria-label="与 ${label} 对话">
        <span class="member-icon">${icon('Reply')}</span>
        <span><strong>${label}</strong><small>${executors[member.executor]} · ${escape(member.duty)}</small></span>
      </button>
      <div class="member-status">
        ${id === 'main' ? status(state.mainTurn === 'running' ? '执行中' : '待命', 'muted') :
          member.task ? status(member.result, resultTone(member)) : status('等待分配', 'muted')}
        <small>${id === 'main' ? '项目负责人' : dispatchState(member)}</small>
      </div>
      <div class="member-model">${model?.route ? routes[model.route].name : member.executor === 'native' ? '由 Roami 管理' : '未配置'}
        ${pending?.state === 'pending' ? `<small class="warn">待生效 · ${routes[pending.route].name}</small>` :
          pending?.state === 'assigned' ? '<small>已保存 · 等待分配</small>' : ''}
      </div>
      <div class="actions member-actions">
        ${member.retired ? `${member.task ? taskLink(id, '查看任务') : ''}${button('operation', '恢复资格', { key: 'retire:' + id })}` :
          `${button('model', editing ? '收起模型' : '改模型', { key: id, expanded: editing })}
          ${id !== 'main' ? button('operation', '移出', { key: 'retire:' + id, tone: 'danger', id: 'remove-' + id, disabled: !!removeHint }) : ''}`}
      </div>
    </div>
    ${selected && member.task && !member.retired ? `<div class="member-context">
      ${taskLink(id, '查看任务')}${button('member-settings', '成员设置', { key: id })}
      ${removeHint ? `<span class="warn">${removeHint}</span>` : ''}
    </div>` : ''}
    ${editing && !member.retired ? modelView() : ''}
  </li>`
}

function retirementBlock(member, id) {
  if (id === 'main') return 'Main 管理项目，不能移出。'
  if (taskActive(member)) return '任务运行中，请先停止并确认结果。'
  if (unknown(member)) return '执行结果待对账。'
  if (state.models[id]?.state === 'pending') return '请先确认选模回执。'
  return ''
}

function teamSettingsView() {
  const pause = state.pause
  const unresolved = pause?.targets.filter(id => unknown(workItem(id))) || []
  return `${block('团队资料', `<form class="form-row team-profile" data-form="team-profile">
    <label for="team-name">团队名称</label><input class="model-select" id="team-name" value="${escape(state.teamNameDraft ?? state.teamName)}" maxlength="100" required>
    <div class="actions"><button type="submit" class="tt-act">保存名称</button></div>
  </form>`)}
  ${block('新任务派发', `<div class="split">${teamDispatch()}</div>
    <p class="muted">暂停后，新任务和受管唤醒等待准入。已启动的工作可继续结算。</p>
    <div class="actions">${button('operation', state.dispatch ? '恢复派发' : '暂停新派发', { key: 'dispatch', disabled: !!state.teamWork })}</div>`)}
  ${block('当前团队工作', `<p class="muted">关闭派发，并请求停止快照中的任务以及正在运行的 Main 回合。</p>
    ${workControlLabel() ? `<p class="warn">${workControlLabel()}${state.teamWork === 'resuming' ? ' · 等待恢复回执' : ''}</p>` : ''}
    ${state.teamWork === 'blocked' ? `<p class="muted">核对以下任务的执行结果后可恢复。</p><div class="actions">${unresolved.map(id => taskLink(id, workItem(id).task)).join('')}</div>` :
      `<div class="actions">${button('operation', ['paused', 'resuming'].includes(state.teamWork) ? '恢复团队工作' : '停止并暂停团队工作', { key: 'team-work', tone: state.teamWork ? '' : 'danger', disabled: ['stopping', 'resuming'].includes(state.teamWork) })}</div>`}`)}`
}

function memberPanel(backControl, closeControl = '') {
  const id = state.managedMember
  const name = escape(targetName(id))
  return `<header class="bar subbar team-pane-head member-pane-head">
    ${backControl}<h2 class="clip" title="${name}" tabindex="-1">${name}</h2>
    <div class="acts">
      <div class="member-tabs" role="tablist" aria-label="${name}面板">${memberSections.map(([key, label]) =>
        `<button type="button" id="member-tab-${key}" class="tab" role="tab" aria-selected="${state.memberTab === key}" aria-controls="member-panel-${key}" tabindex="${state.memberTab === key ? 0 : -1}" data-action="member-tab" data-key="${key}">${label}</button>`).join('')}</div>
      ${closeControl}
    </div>
  </header>
  ${memberSections.map(([key]) => {
    const selected = state.memberTab === key
    return `<div id="member-panel-${key}" class="content scroll member-tab-panel" role="tabpanel" aria-labelledby="member-tab-${key}" tabindex="0" data-scroll="member-${id}-${key}" ${selected ? '' : 'hidden'}>
      ${selected ? `<div class="readable">${{ settings: memberSettingsView, artifacts: memberArtifactsView, tasks: memberTasksView }[key](id)}</div>` : ''}
    </div>`
  }).join('')}`
}

function memberArtifactsView(id) {
  const outputs = memberWorkItems(id).filter(([, work]) => work.artifact)
  if (!outputs.length) return '<p class="muted">暂无产物</p>'
  return `<ul class="member-artifacts">${outputs.map(([, work]) => `<li>
    <p class="muted">${escape(work.task)} · 第 ${work.round} 轮</p>
    <div class="actions">${artifact(work.artifact)}${receipt(work.artifact)}</div>
  </li>`).join('')}</ul>`
}

function memberTasksView(id) {
  const items = memberWorkItems(id)
  return items.length ? taskList(items, true) : '<p class="muted">暂无任务</p>'
}

function selectMemberTab(key) {
  if (state.memberTab === key) return
  state.memberTab = key
  render()
  app.querySelector('[role="tab"][aria-selected="true"]')?.focus({ preventScroll: true })
}

function restoreMemberTask(id, scrollTop) {
  const panel = app.querySelector('.member-tab-panel:not([hidden])')
  if (!panel) return
  panel.scrollTop = scrollTop ?? 0
  panel.querySelector(`[data-action="task"][data-key="${id}"]`)?.focus({ preventScroll: true })
}

function memberSettingsView(id) {
  if (id === 'main') return modelView(state.model === 'review' ? 'review' : 'main')
  const member = members[id]
  const removeHint = retirementBlock(member, id)
  return `${modelView(id, '模型')}
    ${member.retired ? block('成员资格', `<p>已移出 · 历史任务和记录保留。</p>
      <div class="actions">${button('operation', '恢复资格', { key: 'retire:' + id })}</div>`) :
      block('接单与成员资格', `<p>${dispatchState(member)}</p>
        <p class="muted">接单切换仅为方案演示。只影响本成员的新分配与任务续接。现有执行可以结算，其他成员按各自状态接单，团队暂停仍有效。</p>
        <div class="actions">${button('operation', member.paused ? '恢复接单（演示）' : '暂停接单（演示）', { key: 'member-work:' + id })}
          ${button('operation', '移出', { key: 'retire:' + id, tone: 'danger', disabled: Boolean(removeHint) })}</div>
        ${removeHint ? `<p class="warn">${removeHint}</p>` : ''}`)}`
}

function modelRestriction(id) {
  const member = members[id]
  if (!member) return state.mainTurn === 'running' ? 'Main 当前回合正在执行，结束后可更新模型。' : ''
  if (member.retired) return '已移出成员的配置仅供查看。'
  if (member.executor === 'native') return 'Roami 执行器在自身运行配置内设置模型。'
  if (taskActive(member)) return '请先停止当前任务并确认结果。'
  if (unknown(member)) return '请先核对执行结果。'
  if (!configuration[id]?.route) return !state.dispatch ? '首次配置前，请在「团队设置」暂停新派发。' : ''
  if (!member.task) return '模型配置已保存，等待宿主分配首个任务。'
  if (member.executor !== 'claude') return '已配置的成员目前仅支持 Claude Code 切换模型。'
  if (!['live', 'restored'].includes(member.session)) return '原会话暂不可用。请先检查会话状态。'
  return ''
}

function modelView(id = state.model, heading = '') {
  const model = configuration[id]
  const pending = state.models[id]
  const draft = state.modelDrafts[id] || model?.route || 'free'
  const label = id === 'review' ? 'Main · 审查模型' : id === 'main' ? 'Main · 执行模型' : escape(targetName(id))
  const reason = modelRestriction(id)
  const assigning = !model?.route
  return `<section class="member-editor model-editor" aria-label="${label}">
    <div class="split"><h3 tabindex="-1">${heading || label}</h3>
      ${id === 'main' || id === 'review' ? button('model-kind', id === 'main' ? '审查模型' : '执行模型', { key: id === 'main' ? 'review' : 'main' }) : ''}
    </div>
    <dl class="model-facts">
      ${fact('当前配置', model?.route ? routes[model.route].name : '未配置')}
      ${fact('最近一次实际模型', model?.actual ? model.actual + ' · ' + model.actualRound : '尚未确认')}
      ${fact('生效状态', pending?.state === 'pending' ? '待生效 · ' + routes[pending.route].name : pending?.state === 'assigned' ? '已保存 · 等待分配' : pending?.state === 'applied' ? '配置已应用 · 下次请求再核验' : '暂无待生效变更')}
      ${fact('该次费用', model?.cost || '未确认')}
    </dl>
    ${reason ? `<p class="muted form-row">${reason}</p>` : pending?.state === 'pending' ?
      `<div class="actions">${button('model-receipt', '检查回执', { key: id })}</div>` :
      `<form class="form-row" data-form="model" data-model="${id}">
        <label for="route-select">选择路由</label>
        <select class="model-select" id="route-select">${Object.entries(routes).map(([key, route]) => `<option value="${key}" ${key === draft ? 'selected' : ''} ${route.blocked ? 'disabled' : ''}>${route.name} · ${route.cost}</option>`).join('')}</select>
        <p class="muted">${assigning ? '保存后等待任务分配，届时按宿主策略核验模型准入和费用。' : '收到应用回执后更新配置，用于后续执行。Free 候选仍需宿主核验，费用未知的选项暂不可选。'}</p>
        <div class="actions"><button type="submit" class="tt-act primary" ${draft === model?.route ? 'disabled' : ''}>${assigning ? '保存配置' : '提交选模'}</button></div>
      </form>`}
  </section>`
}

function configurationBaseline(version) {
  return block('已保存的项目配置', `<dl class="model-facts">
    ${fact('项目', project.name)}${fact('项目版本', '版本 ' + version)}${fact('基线安排', project.baseline)}
  </dl>`)
}

function adjustView() {
  const preview = state.preview
  const attachments = preview?.attach ? `${escape(targetName(preview.attach))} · ${escape(members[preview.attach].task)}` : '无'
  if (preview) return `${block('发送前确认', `<dl class="model-facts">
    ${fact('接收方', 'Main')}
    ${fact('作用范围', project.name + ' · 本项目')}
    ${fact('项目版本', '版本 ' + preview.revision)}
    ${fact('已保存基线', preview.baseline)}
    ${fact('关联任务', attachments)}
    ${fact('拟调整', preview.change || '提交说明，由 Main 评估')}
  </dl><p class="preview-text form-row">${escape(preview.text)}</p>
  <p class="muted form-row">${canChat() ? 'Main 收到后按权限评估。项目是否更新以保存回执为准。' : reasonMain()}</p>
  <div class="actions">${button('edit-preview', '返回编辑')}${button('submit-preview', '确认发给 Main', { tone: 'primary', disabled: !canChat() })}</div>`)}`
  return `${configurationBaseline(state.revision)}
    <form class="form-row" data-form="adjust">
      <label for="adjust-text">发给 Main · 仅本项目</label>
      <textarea id="adjust-text" class="adjust-draft" data-draft="main" placeholder="写下想调整的目标或团队安排">
${escape(state.drafts.main)}</textarea>
      <label for="change">拟调整事项</label>
      <select id="change" class="model-select">
        <option value="">交给 Main 评估</option>
        <option value="汇总频率：每周改为每两周" ${state.change ? 'selected' : ''}>汇总频率：每周改为每两周</option>
      </select>
      ${state.attach ? `<div class="split"><span>附带 ${escape(targetName(state.attach))} · ${escape(members[state.attach].task)}</span>${button('detach', '移除引用')}</div>` : ''}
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

function pauseSnapshot() {
  return {
    main: state.mainTurn === 'running',
    targets: workItems().filter(([, work]) => !work.retired && (['准备中', '执行中'].includes(work.result) || unknown(work))).map(([id]) => id),
  }
}

function openTask(id) {
  if (phone()) go('task', { task: id, tab: 'team' })
  else if (state.manage) {
    if (state.manage !== 'task') {
      state.taskReturn = { view: state.manage, scrollTop: app.querySelector('.member-tab-panel:not([hidden])')?.scrollTop }
    }
    state.manage = 'task'
    state.task = id
    render()
    app.querySelector('.team-management h2')?.focus({ preventScroll: true })
  } else {
    Object.assign(state, { workspaceTask: id, rightOpen: true, manage: '', manageBack: '', managedMember: '', directoryMenu: '', workspace: 'tasks', tab: 'team' })
    render()
    app.querySelector('[data-scroll="workbench-tasks"]').scrollTop = 0
    app.querySelector(id ? '[data-action=task-list]' : '.task-list button')?.focus({ preventScroll: true })
  }
}

function operation(key) {
  const [action, id] = key.split(':')
  const m = workItem(id)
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
    case 'team-work': {
      if (state.teamWork === 'paused') {
        const pause = state.pause
        confirm('恢复团队工作？', '按已确认的暂停快照续接符合条件的工作，完成后开放新派发。', () => {
          state.teamWork = 'resuming'
          done('已提交恢复请求，等待样例回执')
          setTimeout(() => {
            state.dispatch = false
            for (const target of pause.targets) {
              const item = workItem(target)
              if (!item.retired && !item.paused && item.result === '已停止') item.result = '执行中'
            }
            if (pause.main && state.mainTurn === 'interrupted') state.mainTurn = 'running'
            state.teamWork = ''
            state.pause = null
            done('样例恢复已确认，团队派发已开放')
          }, 450)
        })
      } else if (!state.teamWork) {
        const pause = pauseSnapshot()
        const tasks = pause.targets.map(id => {
          const item = workItem(id)
          return `<li>${escape(item.task)} · ${unknown(item) ? '执行结果待核对' : escape(item.result)}</li>`
        }).join('')
        confirm('停止并暂停团队工作？',
          `将关闭派发。${pause.main ? '请求中断正在运行的 Main 回合。' : 'Main 当前没有运行回合。'}` +
          `${tasks ? '暂停快照中的顶层任务如下。相关子任务也会收到停止请求。' : '当前没有命中的顶层任务。'}`, () => {
            state.pause = pause
            state.teamWork = 'stopping'
            state.dispatch = true
            for (const id of pause.targets) if (!unknown(workItem(id))) workItem(id).result = '正在停止'
            done('已提交停止请求，等待样例回执')
            setTimeout(() => {
              for (const id of pause.targets) {
                const item = workItem(id)
                item.result = unknown(item) ? '结果待确认' : '已停止'
              }
              if (pause.main) state.mainTurn = 'interrupted'
              state.teamWork = pause.targets.some(id => unknown(workItem(id))) ? 'blocked' : 'paused'
              done(workControlLabel())
            }, 450)
          }, true)
        if (tasks) dialog.querySelector('p').insertAdjacentHTML('afterend', `<ul class="pause-targets">${tasks}</ul>`)
      }
      break
    }
    case 'member-work': {
      if (!m || m.retired || !members[id]) return
      const pause = !m.paused
      confirm(`${pause ? '暂停' : '恢复'} ${escape(m.name)} 接单？`,
        `方案演示。只${pause ? '限制' : '重新允许'}该成员接收新分配和新续接。当前任务与其他成员的接单状态保持。`, () => {
          m.paused = pause
          done(pause ? '演示：该成员接单已暂停' : '演示：该成员接单已恢复')
        })
      break
    }
    case 'stop':
      if (!['准备中', '执行中'].includes(m.result)) return
      confirm('停止当前任务？', `请求停止「${escape(m.task)}」第 ${m.round} 轮及受影响的子任务。等待回执期间保留任务绑定。`, () => {
        m.result = '正在停止'
        done('已请求停止当前任务')
        setTimeout(() => {
          if (m.result !== '正在停止') return
          m.result = '已停止'
          done('已取得样例停止回执')
        }, 650)
      }, true)
      break
    case 'reconcile':
      confirm('检查执行状态？', `按当前轮次核对「${escape(m.task)}」的宿主凭据。证据不足时继续等待对账。`, () => {
        if (m.result === '正在停止') {
          done('停止凭据尚未读回')
        } else if (!m.reconcileChecked) {
          m.reconcileChecked = true
          done('样例结果仍待确认，恢复继续受限')
        } else {
          m.unsettled = false
          m.result = '已停止'
          m.session = 'ready'
          if (state.teamWork === 'blocked' && state.pause.targets.every(id => !unknown(workItem(id)))) state.teamWork = 'paused'
          done('样例对账已确认停止及结果')
        }
      })
      break
    case 'retire': {
      if (!m || id === 'main' || (!m.retired && retirementBlock(m, id))) return
      const restoring = m.retired
      const name = escape(m.name)
      confirm(restoring ? `恢复 ${name} 的成员资格？` : `移出 ${name}？`,
        restoring ? '成员会回到名册和办公室。原会话和任务仍按现有状态处理。' :
          '成员将离开名册和办公室，历史任务、产物、记忆及成员身份会保留。可从「已移出成员」恢复资格。', () => {
          if (m.retired !== restoring || (!restoring && retirementBlock(m, id))) return announce('成员状态已变更，请复核后再操作。')
          m.retired = !restoring
          state.selected = restoring ? id : 'main'
          state.model = ''
          state.retiredOpen = true
          done(restoring ? '成员资格已恢复' : '已移出成员，历史任务已保留')
          app.querySelector(restoring ? '#member-' + id + ' button' : '#retired summary')?.focus()
        }, !restoring)
      break
    }
    case 'continue':
      if (!memberCanWork(m) || m.result !== '已停止') return
      confirm('继续此任务？', `宿主将复核「${m.task}」和当前模型准入，再受理下一次执行。`, () => {
        m.result = '执行中'
        done('继续请求已受理')
      })
      break
  }
}
function done(text) {
  render()
  announce(text)
}
function send(key, text, files = []) {
  const reason = deliveryBlock(key)
  if (reason) { announce(reason); return false }
  const messages = state.messages[key] ||= []
  const receipt = key === 'group' ? '样例已提交' : '样例已受理'
  messages.push({ text, receipt, files })
  if (key === 'main') {
    state.attach = ''
    app.querySelector('.composer-reference')?.remove()
  }
  state.drafts[key] = ''
  state.files[key] = []
  state.chatScroll[key] = Number.MAX_SAFE_INTEGER
  announce('样例回执 · ' + (key === 'group' ? '已提交到团队群聊' : '已提交给 ' + targetName(key)))
  const log = app.querySelector(`[data-scroll="chat-${key}"]`)
  if (log) {
    log.querySelector('.chat-messages').insertAdjacentHTML('beforeend', message('你', text, 'User', receipt, files))
    log.scrollTop = log.scrollHeight
    state.chatScroll[key] = log.scrollTop
  }
  return true
}

function submitChat(key) {
  if (!chatOpen(key)) { announce('接收方已变化。草稿已保留。'); return false }
  const text = state.drafts[key] || ''
  const files = state.files[key] || []
  if (!text.trim() && !files.length) return false
  if (deliveryBlock(key)) { announce(deliveryBlock(key)); return false }
  const id = state.attach
  if (key !== 'main' || !id) return send(key, text, files)
  confirm('确认发给 Main？', `仅本项目。将附带 ${escape(targetName(id))} 与「${escape(members[id].task)}」。`, () => {
    if (!chatOpen(key) || state.attach !== id || members[id].retired) return announce('接收方或引用已变化。草稿已保留。')
    if (send(key, text + '\n' + targetName(id) + ' · ' + members[id].task, files)) mountComposer()
  })
  return false
}

function closeManagement() {
  const view = state.manage === 'task' ? state.taskReturn?.view : state.manage
  state.manage = ''
  state.manageBack = ''
  state.taskReturn = null
  render()
  const row = app.querySelector(`[data-thread="${state.managedMember}"]`)
  const trigger = view === 'member' ? directoryAnchor(row) : app.querySelector(`[data-action="${view === 'add' ? 'add' : 'manage-open'}"]`)
  trigger?.focus({ preventScroll: true })
}

app.addEventListener('contextmenu', event => {
  const row = event.target.closest('[data-thread]')
  if (!row) return
  event.preventDefault()
  state.directoryMenu = row.dataset.thread
  render()
})
document.addEventListener('keydown', event => {
  const tab = event.target.closest('[data-action="member-tab"]')
  if (tab && ['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) {
    event.preventDefault()
    const current = memberSections.findIndex(([key]) => key === tab.dataset.key)
    const last = memberSections.length - 1
    const next = { ArrowLeft: current === 0 ? last : current - 1, ArrowRight: current === last ? 0 : current + 1, Home: 0, End: last }[event.key]
    selectMemberTab(memberSections[next][0])
    return
  }
  const row = event.target.closest('[data-thread]')
  if (row && (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10'))) {
    event.preventDefault()
    state.directoryMenu = row.dataset.thread
    render()
    app.querySelector('.directory-menu button')?.focus({ preventScroll: true })
    return
  }
  if (event.key !== 'Escape' || !state.directoryMenu) return
  event.preventDefault()
  const id = state.directoryMenu
  state.directoryMenu = ''
  render()
  directoryAnchor(app.querySelector(`[data-thread="${id}"]`))?.focus({ preventScroll: true })
})

app.addEventListener('click', event => {
  const control = event.target.closest('[data-action]')
  if (state.directoryMenu && !event.target.closest('.directory-menu')) {
    state.directoryMenu = ''
    if (!control) render()
  }
  if (!control || control.disabled) return
  const { action, key } = control.dataset
  state.directoryMenu = ''
  if (['back', 'tab', 'destination', 'open-chat', 'open-member', 'model', 'task', 'open-tasks', 'adjust'].includes(action)) notice.textContent = ''
  switch (action) {
    case 'back': goBack(); break
    case 'tab':
      Object.assign(state, { tab: key, page: '', manage: '' })
      render({ focus: true })
      break
    case 'destination':
      Object.assign(state, { destination: key, page: '', manage: '' })
      render({ focus: true })
      break
    case 'tone':
      root.dataset.theme = root.dataset.theme === 'light' ? 'dark' : 'light'
      render()
      break
    case 'directory': go('directory'); break
    case 'open-chat':
    case 'open-member': openConversation(key); break
    case 'manage-open':
      openManagement('settings')
      break
    case 'manage-close': closeManagement(); break
    case 'manage-return':
      if (state.manage === 'task') {
        const previous = state.taskReturn
        state.manage = previous?.view || 'members'
        state.taskReturn = null
        render()
        app.querySelector('.team-management h2')?.focus({ preventScroll: true })
        if (state.manage === 'member') restoreMemberTask(state.task, previous?.scrollTop)
      } else {
        state.manage = state.manageBack || 'members'
        state.manageBack = ''
        render()
        app.querySelector('.team-management h2')?.focus({ preventScroll: true })
      }
      break
    case 'manage-tab':
      if (phone()) {
        const next = key === 'settings' ? 'team-settings' : 'team-admin'
        if (state.page !== next) {
          if (state.history.at(-1)?.page === next) goBack()
          else go(next)
        }
      } else openManagement(key)
      break
    case 'member-settings':
      openManagement('member', key)
      break
    case 'member-tab': selectMemberTab(key); break
    case 'select-member': selectMember(key); break
    case 'add':
      openManagement('add')
      if (!phone()) app.querySelector('#member-name')?.focus()
      break
    case 'add-cancel':
      if (phone()) goBack()
      else if (state.manageBack) openManagement(state.manageBack)
      else closeManagement()
      break
    case 'model':
      state.selected = key
      state.model = state.model === key || (key === 'main' && state.model === 'review') ? '' : key
      render()
      if (state.model) app.querySelector('.model-editor')?.scrollIntoView({ block: 'nearest' })
      else app.querySelector('#member-' + key + ' [data-action=model]')?.focus()
      break
    case 'model-kind':
      state.model = key
      render()
      app.querySelector('.model-editor select, .model-editor button')?.focus()
      break
    case 'open-tasks':
    case 'task': openTask(key); break
    case 'task-list': openTask(''); break
    case 'workspace-tab':
      state.workspace = key
      render()
      break
    case 'workspace-close':
      state.rightOpen = false
      render()
      app.querySelector('[data-action=workspace-open]')?.focus()
      break
    case 'workspace-open':
      Object.assign(state, { manage: '', manageBack: '', taskReturn: null, rightOpen: true })
      render()
      app.querySelector('.workbench [aria-current]')?.focus()
      break
    case 'office': go('office'); break
    case 'office-manage': go('conversation', { recipient: state.selected }); break
    case 'office-retry': studio.retry(); render(); break
    case 'motion': studio.toggle(); render(); break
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
      go('conversation', { recipient: 'main', tab: 'team' })
      break
    }
    case 'explain':
      confirm('向 Main 说明？', `将附上 ${escape(targetName(key))} 和「${escape(members[key].task)}」供确认。进入 Main 后仍可移除引用。`, () => {
        state.attach = key
        go('conversation', { recipient: 'main' })
      })
      break
    case 'detach': state.attach = ''; render(); break
    case 'read': announce('已重新读取任务详情。原会话 ' + sessions[members[key].session][0]); break
    case 'session':
      if (key === 'main' || canOpenSession(members[key])) go('session', { recipient: key })
      break
    case 'operation': operation(key); break
    case 'model-receipt': {
      const pending = state.models[key]
      if (pending?.state !== 'pending') break
      const model = configuration[key]
      model.route = pending.route
      pending.state = 'applied'
      done('已取得模型应用回执')
      break
    }
  }
})
app.addEventListener('toggle', ({ target }) => {
  if (target.id === 'thread-history') state.historyOpen = target.open
  if (target.id === 'retired') state.retiredOpen = target.open
  if (target.id === 'local-model-record') state.commandExpanded = target.open
}, true)
app.addEventListener('change', ({ target }) => {
  if (target.id === 'change') state.change = target.value
  if (target.id === 'member-executor') state.addDraft.executor = target.value
  if (target.id === 'route-select') {
    const id = target.form.dataset.model
    state.modelDrafts[id] = target.value
    target.form.querySelector('[type=submit]').disabled = target.value === configuration[id]?.route
  }
})
app.addEventListener('input', ({ target }) => {
  if (target.dataset.draft) state.drafts[target.dataset.draft] = target.value
  if (target.id === 'team-name') state.teamNameDraft = target.value
  if (['member-name', 'member-duty'].includes(target.id)) {
    state.addDraft[target.name] = target.value
    state.addError = ''
    document.querySelector('#add-error').hidden = true
  }
})
app.addEventListener('submit', event => {
  event.preventDefault()
  switch (event.target.dataset.form) {
    case 'team-profile': {
      const name = state.teamNameDraft?.trim()
      if (name) state.teamName = name
      state.teamNameDraft = null
      done('样例团队名称已保存')
      break
    }
    case 'adjust': {
      const text = state.drafts.main || ''
      if (!text.trim() && !state.change) return announce('请填写说明或选择拟调整事项')
      state.preview = { text, change: state.change, attach: state.attach, revision: state.revision, baseline: project.baseline }
      render({ focus: true })
      break
    }
    case 'add': {
      const { name = '', duty = '', executor } = state.addDraft
      const normalized = name.trim().toLowerCase()
      if (!normalized || !duty.trim() || !Object.hasOwn(executors, executor)) {
        state.addError = '请填写成员名称、职责并选择执行器。'
      } else if (['main', 'leader'].includes(normalized) || Object.values(members).some(member => member.name.toLowerCase() === normalized)) {
        state.addError = '该名称已使用，请更换名称。可在已移出成员中恢复原身份。'
      }
      if (state.addError) {
        const error = document.querySelector('#add-error')
        error.hidden = false
        error.textContent = state.addError
        return
      }
      const id = 'sample-' + state.nextId++
      members[id] = { name: name.trim(), duty: duty.trim(), executor, result: '等待分配' }
      Object.assign(state, { selected: id, managedMember: id, memberTab: 'settings', addDraft: { executor: 'claude' }, model: id })
      if (phone()) state.page = 'member-settings'
      else state.manage = 'member'
      done('成员已添加')
      app.querySelector('.team-management h2, .route h2')?.focus({ preventScroll: true })
      break
    }
    case 'model': {
      const id = event.target.dataset.model
      const route = event.target.querySelector('#route-select').value
      const assigning = !configuration[id]?.route
      if (!routes[route] || routes[route].blocked || modelRestriction(id) || configuration[id]?.route === route || state.models[id]?.state === 'pending') return
      const name = id === 'review' ? 'Main 审查模型' : escape(targetName(id))
      confirm(`为 ${name} ${assigning ? '保存模型配置' : '提交选模'}？`,
        assigning ? `${routes[route].name}。保存后等待任务分配，后续请求按当时的宿主策略核验模型和费用。` :
          `${routes[route].name}。本次仅允许免费路径，宿主仍须核验。应用回执读回后更新配置。`, () => {
          if (modelRestriction(id) || state.models[id]?.state === 'pending') return announce('配置条件已变化，请复核当前状态。')
          delete state.modelDrafts[id]
          if (assigning) configuration[id] = { route }
          state.models[id] = { route, state: assigning ? 'assigned' : 'pending' }
          done(assigning ? '模型配置已保存，等待分配' : '模型选择已提交，等待回执')
          app.querySelector('.model-editor [data-action=model-receipt], .model-editor h3')?.focus()
        })
      break
    }
  }
})
let layout = window.RoamiOffice?.getLayout()
if (layout && window.RoamiConversation) {
  new MutationObserver(() => {
    const next = window.RoamiOffice.getLayout()
    const changed = next.size !== layout.size || next.coarse !== layout.coarse || next.reducedMotion !== layout.reducedMotion
    layout = next
    if (changed) render()
  }).observe(root, { attributes: true, attributeFilter: ['data-size', 'data-pointer'] })
  render()
} else {
  app.innerHTML = '<main class="content"><p>预览资源未构建，请按 README 生成独立预览包。</p><a href="index.html">返回设计概览</a></main>'
}
