// Cross-frame AXTree pruning, snapshot formatting, @ref registry, and CDP node resolution.

const CONTAINER_ROLES = new Set(['generic', 'none', 'container'])

const TEXT_ROLES = new Set(['statictext', 'inlinetextbox', 'linebreak', 'text'])

const INTERACTIVE_ROLES = new Set([
  'link',
  'button',
  'textbox',
  'checkbox',
  'radio',
  'combobox',
  'listbox',
  'menuitem',
  'menuitemcheckbox',
  'menuitemradio',
  'tab',
  'switch',
  'slider',
  'searchbox',
  'spinbutton',
  'option',
  'treeitem',
])

const SEMANTIC_ROLES = new Set([
  'iframe',
  'image',
  'img',
  'canvas',
  'svg',
  'listitem',
  'cell',
  'row',
  'heading',
  ...INTERACTIVE_ROLES,
])

const NON_ACTIONABLE_FOCUSABLE_ROLES = new Set([
  'rootwebarea',
  'webarea',
  'document',
  'iframe',
])

const ZERO_WIDTH_RE = /[\u200b-\u200d\ufeff]/g
const WHITESPACE_RE = /[\s\u00a0]+/g
const MAX_EPOCHS_PER_KEY = 2

let nextSnapshotEpoch = 1

function readAxValue(field) {
  if (field == null) return ''
  if (typeof field === 'object' && 'value' in field) {
    return field.value == null ? '' : String(field.value)
  }
  return String(field)
}

function cleanText(raw) {
  if (!raw) return ''
  return String(raw).replace(ZERO_WIDTH_RE, '').replace(WHITESPACE_RE, ' ').trim()
}

function hasTrueProperty(properties, propName) {
  if (!Array.isArray(properties)) return false
  for (const prop of properties) {
    if (prop?.name === propName && prop?.value?.value === true) return true
  }
  return false
}

function isActionableNode(node) {
  if (typeof node.backendDOMNodeId !== 'number' || !Number.isFinite(node.backendDOMNodeId)) {
    return false
  }
  const roleLower = node.role.toLowerCase()
  if (INTERACTIVE_ROLES.has(roleLower)) return true
  if (NON_ACTIONABLE_FOCUSABLE_ROLES.has(roleLower)) return false
  return hasTrueProperty(node.properties, 'focusable')
}

export function pruneAxTree(axNodes, { interactiveOnly = false } = {}) {
  if (!Array.isArray(axNodes) || axNodes.length === 0) return []

  const byId = new Map()
  const childIdsByParent = new Map()
  const referencedAsChild = new Set()

  for (const raw of axNodes) {
    if (!raw || raw.nodeId == null) continue
    const id = String(raw.nodeId)
    byId.set(id, raw)
    const ids = Array.isArray(raw.childIds) ? raw.childIds.map(String) : []
    childIdsByParent.set(id, ids)
    for (const cid of ids) referencedAsChild.add(cid)
  }

  for (const raw of axNodes) {
    if (!raw || raw.nodeId == null || raw.parentId == null) continue
    const id = String(raw.nodeId)
    const pid = String(raw.parentId)
    if (!byId.has(pid)) continue
    const siblings = childIdsByParent.get(pid)
    if (!siblings.includes(id)) {
      siblings.push(id)
      referencedAsChild.add(id)
    }
  }

  const rootIds = []
  for (const raw of axNodes) {
    if (!raw || raw.nodeId == null) continue
    const id = String(raw.nodeId)
    if (!referencedAsChild.has(id)) rootIds.push(id)
  }

  const visited = new Set()

  function visit(nodeId) {
    if (visited.has(nodeId)) return []
    const raw = byId.get(nodeId)
    if (!raw) return []
    visited.add(nodeId)

    const rawChildIds = childIdsByParent.get(nodeId) || []
    const children = []
    for (const cid of rawChildIds) {
      const pruned = visit(cid)
      for (const child of pruned) children.push(child)
    }

    if (raw.ignored) return children

    const role = readAxValue(raw.role).trim()
    const roleLower = role.toLowerCase()
    const name = cleanText(readAxValue(raw.name))
    const value = cleanText(readAxValue(raw.value))

    if (TEXT_ROLES.has(roleLower)) {
      if (!name && !value) return children
      if (interactiveOnly) return children
    }

    if (CONTAINER_ROLES.has(roleLower) && !name && !value) {
      if (children.length === 0) return []
      if (children.length === 1) return children
    }

    if (interactiveOnly && !INTERACTIVE_ROLES.has(roleLower) && roleLower !== 'iframe') {
      return children
    }

    if (!role && !name && !value && !SEMANTIC_ROLES.has(roleLower)) {
      return children
    }

    const node = {
      nodeId,
      role,
      name,
      children,
    }
    if (value) node.value = value
    if (typeof raw.backendDOMNodeId === 'number' && Number.isFinite(raw.backendDOMNodeId)) {
      node.backendDOMNodeId = raw.backendDOMNodeId
    }
    if (raw.frameId) node.frameId = String(raw.frameId)
    if (Array.isArray(raw.properties) && raw.properties.length > 0) {
      node.properties = raw.properties
    }
    return [node]
  }

  const result = []
  for (const rootId of rootIds) {
    for (const node of visit(rootId)) result.push(node)
  }
  return result
}

function findIframeOwner(nodes, childFrameId, parentFrameId, preferEmpty) {
  for (const node of nodes) {
    const isIframe = node.role.toLowerCase() === 'iframe'
    if (isIframe && !node._mountedFrameId) {
      if (node.frameId && node.frameId === childFrameId) return node
      if (preferEmpty && node.children.length === 0 && (!node.frameId || node.frameId === parentFrameId)) {
        return node
      }
    }
    if (node.children.length > 0) {
      const found = findIframeOwner(node.children, childFrameId, parentFrameId, preferEmpty)
      if (found) return found
    }
  }
  return null
}

function tagRootFrameMeta(nodes, frameMeta) {
  for (const node of nodes) {
    node._frameMeta = frameMeta
  }
}

function truncateText(text, maxChars) {
  if (typeof maxChars !== 'number' || maxChars <= 0 || text.length <= maxChars) {
    return { content: text, truncated: false }
  }
  const marker = '\n...[truncated]'
  if (maxChars <= marker.length) {
    return { content: text.slice(0, maxChars), truncated: true }
  }
  const budget = maxChars - marker.length
  const slice = text.slice(0, budget)
  const lastNewline = slice.lastIndexOf('\n')
  const cut = lastNewline > 0 ? slice.slice(0, lastNewline) : slice
  return { content: `${cut}${marker}`, truncated: true }
}

function formatNodeLine(node, depth) {
  const indent = '  '.repeat(depth)
  if (node._syntheticIframeHeader) {
    return `${indent}[iframe frameId=${node._syntheticIframeHeader}]`
  }
  const parts = [node.role || 'node']
  if (node.name) parts.push(JSON.stringify(node.name))
  if (node.value && node.value !== node.name) parts.push(`value=${JSON.stringify(node.value)}`)
  if (node._mountedFrameId) parts.push(`[frameId=${node._mountedFrameId}]`)
  if (node.refId != null) parts.push(`[ref=${node.refId}]`)
  return `${indent}${parts.join(' ')}`
}

export async function captureSnapshot(
  session,
  { viewport = false, interactive = false, maxChars = 12000, timeoutMs = 10000 } = {},
) {
  void viewport
  const rawFrames = session.frameSessions
    ? await session.frameSessions({ timeoutMs })
    : [{ frameId: 'main', parentFrameId: null, sessionId: session.sessionId, isOopif: false }]

  const frames = Array.isArray(rawFrames) && rawFrames.length > 0
    ? rawFrames
    : [{ frameId: 'main', parentFrameId: null, sessionId: session.sessionId, isOopif: false }]

  const frameById = new Map()
  const uniqueSessionIds = []
  const seenSessions = new Set()

  for (const frame of frames) {
    frameById.set(frame.frameId, frame)
    if (!seenSessions.has(frame.sessionId)) {
      seenSessions.add(frame.sessionId)
      uniqueSessionIds.push(frame.sessionId)
    }
  }

  const mainFrame = frames.find(f => !f.parentFrameId) || frames[0]

  const treeEntries = await Promise.all(
    uniqueSessionIds.map(async sessionId => {
      const isMain = sessionId === mainFrame.sessionId
      try {
        await session.send('Accessibility.enable', {}, { sessionId, timeoutMs }).catch(() => {})
        const res = await session.send('Accessibility.getFullAXTree', {}, { sessionId, timeoutMs })
        const pruned = pruneAxTree(res?.nodes || [], { interactiveOnly: interactive })
        return [sessionId, pruned]
      } catch (error) {
        if (isMain) throw error
        return [sessionId, []]
      }
    }),
  )

  const treesBySession = new Map(treeEntries)
  const rootTree = treesBySession.get(mainFrame.sessionId) || []

  // Mount only one root frame per non-main CDP session: same-process child iframes inside an
  // OOPIF share its sessionId and are already included in that session's AXTree.
  const mountedSessions = new Set([mainFrame.sessionId])
  const oopifFrames = []
  for (const frame of frames) {
    if (mountedSessions.has(frame.sessionId)) continue
    mountedSessions.add(frame.sessionId)
    oopifFrames.push(frame)
  }
  const treeByFrameId = new Map([[mainFrame.frameId, rootTree]])
  for (const frame of oopifFrames) {
    const childTree = treesBySession.get(frame.sessionId) || []
    tagRootFrameMeta(childTree, frame)
    treeByFrameId.set(frame.frameId, childTree)
  }

  for (const frame of oopifFrames) {
    const childTree = treeByFrameId.get(frame.frameId) || []
    const parentFrameId = frame.parentFrameId || mainFrame.frameId
    const parentTree = treeByFrameId.get(parentFrameId) || rootTree
    const owner =
      findIframeOwner(parentTree, frame.frameId, parentFrameId, false) ||
      findIframeOwner(parentTree, frame.frameId, parentFrameId, true)
    if (owner) {
      owner._mountedFrameId = frame.frameId
      owner.children.push(...childTree)
    } else {
      parentTree.push({
        nodeId: `synthetic-iframe:${frame.frameId}`,
        role: 'iframe',
        name: '',
        _syntheticIframeHeader: frame.frameId,
        _frameMeta: frame,
        children: childTree,
      })
    }
  }

  const refs = new Map()
  const lines = []
  let nextRefId = 1

  function walkAndFormat(nodes, depth, inheritedFrame) {
    for (const node of nodes) {
      let currentFrame = node._frameMeta || inheritedFrame
      if (node.frameId && frameById.has(node.frameId)) {
        currentFrame = frameById.get(node.frameId)
      } else if (node.frameId && node.frameId !== currentFrame.frameId) {
        currentFrame = {
          frameId: node.frameId,
          parentFrameId: currentFrame.frameId,
          sessionId: currentFrame.sessionId,
          isOopif: currentFrame.isOopif,
        }
      }

      if (!node._syntheticIframeHeader && isActionableNode(node)) {
        const refId = nextRefId++
        node.refId = refId
        refs.set(refId, {
          refId,
          backendNodeId: node.backendDOMNodeId,
          frameId: currentFrame.frameId,
          sessionId: currentFrame.sessionId,
          isOopif: Boolean(currentFrame.isOopif),
          role: node.role,
          name: node.name,
        })
      }

      lines.push(formatNodeLine(node, depth))
      if (node.children.length > 0) {
        walkAndFormat(node.children, depth + 1, currentFrame)
      }
    }
  }

  walkAndFormat(rootTree, 0, mainFrame)

  const { content, truncated } = truncateText(lines.join('\n'), maxChars)
  const epoch = nextSnapshotEpoch++
  return { content, truncated, epoch, refs }
}

function parseRefId(refInput) {
  if (typeof refInput === 'number') {
    return Number.isInteger(refInput) && refInput > 0 ? refInput : null
  }
  if (typeof refInput === 'string') {
    const trimmed = refInput.trim()
    const match = /^@?(\d+)$/.exec(trimmed)
    if (!match) return null
    const parsed = Number(match[1])
    return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
  }
  return null
}

export class RefRegistry {
  constructor() {
    this.snapshotsByKey = new Map()
  }

  set(key, snapshot) {
    const existing = this.snapshotsByKey.get(key) || []
    const next = [snapshot, ...existing].slice(0, MAX_EPOCHS_PER_KEY)
    this.snapshotsByKey.set(key, next)
  }

  resolve(key, refInput) {
    const refId = parseRefId(refInput)
    if (refId == null) throw new Error('CHROME_REF_STALE')
    const epochs = this.snapshotsByKey.get(key)
    if (!epochs || epochs.length === 0) throw new Error('CHROME_REF_STALE')
    for (const snapshot of epochs) {
      const entry = snapshot?.refs?.get(refId)
      if (entry) return entry
    }
    throw new Error('CHROME_REF_STALE')
  }

  invalidate(key) {
    this.snapshotsByKey.delete(key)
  }
}

export async function resolveRefPoint(session, refEntry, { timeoutMs = 5000 } = {}) {
  const { sessionId, backendNodeId } = refEntry
  let resolved
  try {
    resolved = await session.send(
      'DOM.resolveNode',
      { backendNodeId },
      { sessionId, timeoutMs },
    )
  } catch {
    throw new Error('CHROME_REF_STALE')
  }
  const objectId = resolved?.object?.objectId
  if (!objectId) throw new Error('CHROME_REF_STALE')

  let x, y
  try {
    await session.send(
      'DOM.scrollIntoViewIfNeeded',
      { objectId },
      { sessionId, timeoutMs },
    ).catch(() => {})

    let box
    try {
      box = await session.send(
        'DOM.getBoxModel',
        { objectId },
        { sessionId, timeoutMs },
      )
    } catch {
      throw new Error('CHROME_REF_NOT_VISIBLE')
    }
    const quad = box?.model?.content
    if (!Array.isArray(quad) || quad.length < 8) {
      throw new Error('CHROME_REF_NOT_VISIBLE')
    }
    const width = Math.hypot(quad[2] - quad[0], quad[3] - quad[1])
    const height = Math.hypot(quad[6] - quad[0], quad[7] - quad[1])
    if (!(width > 0 && height > 0)) {
      throw new Error('CHROME_REF_NOT_VISIBLE')
    }
    x = (quad[0] + quad[2] + quad[4] + quad[6]) / 4
    y = (quad[1] + quad[3] + quad[5] + quad[7]) / 4
  } finally {
    await session.send(
      'Runtime.releaseObject',
      { objectId },
      { sessionId, timeoutMs },
    ).catch(() => {})
  }

  // Translate OOPIF-local coordinates into the top-level viewport by walking ancestor <iframe> owners.
  let dispatchSessionId = sessionId
  if (refEntry.isOopif && session.sessionId && sessionId !== session.sessionId && typeof session.frameSessions === 'function') {
    const frames = await session.frameSessions({ timeoutMs }).catch(() => [])
    const byId = new Map(frames.map(f => [f.frameId, f]))
    let current = byId.get(refEntry.frameId)
    const visited = new Set()
    while (current?.parentFrameId && !visited.has(current.frameId)) {
      visited.add(current.frameId)
      const parent = byId.get(current.parentFrameId)
      if (!parent) break
      try {
        const owner = await session.send('DOM.getFrameOwner', { frameId: current.frameId }, { sessionId: parent.sessionId, timeoutMs })
        if (owner?.backendNodeId) {
          await session.send('DOM.scrollIntoViewIfNeeded', { backendNodeId: owner.backendNodeId }, { sessionId: parent.sessionId, timeoutMs }).catch(() => {})
          const ownerBox = await session.send('DOM.getBoxModel', { backendNodeId: owner.backendNodeId }, { sessionId: parent.sessionId, timeoutMs })
          const oq = ownerBox?.model?.content
          if (Array.isArray(oq) && oq.length >= 8) {
            x += oq[0]
            y += oq[1]
          }
        }
      } catch {
        throw new Error('CHROME_REF_NOT_VISIBLE')
      }
      current = parent
    }
    dispatchSessionId = session.sessionId
  }

  return { x, y, sessionId, dispatchSessionId, backendNodeId }
}
