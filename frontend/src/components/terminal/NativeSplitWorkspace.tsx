import { forwardRef, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import { PlusIcon } from '../../icons'
import Term, { type TermHandle, type TermStatus } from './Terminal'
import SplitTree from './SplitTree'
import { collectPaneIds } from './native-protocol'
import type { WindowLayout } from './native-protocol'
import type { SessionWindowsState } from './terminal-layout-menu'
import './NativeSplitWorkspace.css'

const MAX_WEBGL_PANES = 3

export interface NativeSplitWorkspaceHandle extends TermHandle {
  activePaneId: () => string | undefined
  sendToPane: (paneId: string, data: string, keepFocus?: boolean) => boolean
  paneContainerRect: (paneId?: string) => { x: number; y: number; width: number; height: number } | null
}

export interface NativeSplitWorkspaceProps {
  name: string
  fontSize: number
  active: boolean
  viewportActive?: boolean
  layoutState?: SessionWindowsState | null
  layoutLoading?: boolean
  onLayoutRefresh?: () => void
  onFocusPane?: (windowId: string, paneId: string) => void
  onResizeSplit?: (windowId: string, nodeId: string, ratio: number, expectedVersion: number) => void
  onSelectWindow?: (windowId: string) => void
  onNewWindow?: () => void
  onStatus?: (s: TermStatus) => void
  onRevived?: (from: string, to: string) => void
  onContextMenu?: (e: { x: number; y: number; selection: string; paneId?: string }) => void
  onSelectionMenu?: (e: { x: number; y: number; selection: string; paneId?: string }) => void
  onPaste?: (paneId?: string) => void
  onImagePaste?: (files: File[], paneId?: string) => void
}

// Product-level split terminal workspace: each native pane is mounted as an independent
// <Term paneId={...} /> instance inside SplitTree so selection, multi-line copy, select-all,
// and scrollback remain cleanly isolated per pane. Single-pane sessions render a single <Term>.
const NativeSplitWorkspace = forwardRef<NativeSplitWorkspaceHandle, NativeSplitWorkspaceProps>(
  function NativeSplitWorkspace(
    {
      name,
      fontSize,
      active,
      viewportActive,
      layoutState,
      layoutLoading = false,
      onLayoutRefresh,
      onFocusPane,
      onResizeSplit,
      onSelectWindow,
      onNewWindow,
      onStatus,
      onRevived,
      onContextMenu,
      onSelectionMenu,
      onPaste,
      onImagePaste,
    },
    ref,
  ) {
    const { t } = useI18n()
    const paneRefs = useRef<Record<string, TermHandle | null>>({})
    const singleRef = useRef<TermHandle | null>(null)
    const layoutDebounceRef = useRef<ReturnType<typeof setTimeout>>()

    const nativeWindows = useMemo<WindowLayout[]>(() => {
      if (layoutState?.backend !== 'native' || !layoutState.windows?.length) return []
      return layoutState.windows
        .filter((w) => !!w?.layout)
        .map((w) => {
          const paneIds = collectPaneIds(w.layout!)
          const activePaneId =
            (w.activePaneId && paneIds.includes(w.activePaneId) && w.activePaneId) ||
            (w.id === layoutState.activeWindowId && layoutState.activePaneId && paneIds.includes(layoutState.activePaneId) && layoutState.activePaneId) ||
            paneIds[0] ||
            ''
          return {
            id: w.id,
            name: w.name,
            activePaneId,
            version: w.version ?? 1,
            layout: w.layout!,
          }
        })
    }, [layoutState])

    const nativeWindow = useMemo<WindowLayout | null>(() => {
      if (!nativeWindows.length) return null
      return (
        nativeWindows.find((w) => w.id === layoutState?.activeWindowId) ||
        nativeWindows.find((w) => layoutState?.windows?.some((raw) => raw.id === w.id && raw.active)) ||
        nativeWindows[0]
      )
    }, [nativeWindows, layoutState])

    const [focusedPaneId, setFocusedPaneId] = useState('')
    const [recentPanes, setRecentPanes] = useState<string[]>([])

    useEffect(() => {
      if (!nativeWindow) return
      const next = nativeWindow.activePaneId
      if (!next) return
      setFocusedPaneId(next)
      setRecentPanes((prev) => [next, ...prev.filter((id) => id !== next)].slice(0, MAX_WEBGL_PANES))
    }, [nativeWindow?.id, nativeWindow?.activePaneId])

    useEffect(() => () => clearTimeout(layoutDebounceRef.current), [])

    const scheduleLayoutRefresh = useCallback(() => {
      if (!onLayoutRefresh) return
      clearTimeout(layoutDebounceRef.current)
      layoutDebounceRef.current = setTimeout(() => {
        onLayoutRefresh()
      }, 60)
    }, [onLayoutRefresh])

    const currentPaneId = nativeWindow
      ? (focusedPaneId && collectPaneIds(nativeWindow.layout).includes(focusedPaneId)
          ? focusedPaneId
          : nativeWindow.activePaneId)
      : undefined

    const targetHandle = () => {
      if (nativeWindow && currentPaneId) {
        return paneRefs.current[currentPaneId] || paneRefs.current[nativeWindow.activePaneId] || null
      }
      return singleRef.current
    }

    const handleFocusPane = useCallback(
      (paneId: string) => {
        if (!nativeWindow || !paneId) return
        setFocusedPaneId(paneId)
        setRecentPanes((prev) => [paneId, ...prev.filter((id) => id !== paneId)].slice(0, MAX_WEBGL_PANES))
        if (paneId !== nativeWindow.activePaneId) {
          onFocusPane?.(nativeWindow.id, paneId)
        }
      },
      [nativeWindow, onFocusPane],
    )

    useImperativeHandle(ref, () => ({
      activePaneId: () => currentPaneId,
      sendToPane: (paneId, data, keepFocus) => {
        const h = paneRefs.current[paneId]
        if (!h) return false
        h.send(data, keepFocus)
        return true
      },
      paneContainerRect: (paneId) => {
        const pid = paneId || currentPaneId
        if (nativeWindow && pid) {
          return paneRefs.current[pid]?.containerRect() ?? null
        }
        return singleRef.current?.containerRect() ?? null
      },
      send: (s, keepFocus) => targetHandle()?.send(s, keepFocus),
      fit: () => {
        if (nativeWindow) {
          for (const pid of collectPaneIds(nativeWindow.layout)) {
            paneRefs.current[pid]?.fit()
          }
          return
        }
        singleRef.current?.fit()
      },
      copy: () => targetHandle()?.copy() ?? false,
      selection: () => targetHandle()?.selection() ?? '',
      selectAll: () => targetHandle()?.selectAll(),
      clearSelection: () => targetHandle()?.clearSelection(),
      focus: () => targetHandle()?.focus(),
      reconnect: () => targetHandle()?.reconnect(),
      scroll: (lines) => targetHandle()?.scroll(lines),
      toBottom: () => targetHandle()?.toBottom(),
      selectPaneAt: (clientX, clientY) => targetHandle()?.selectPaneAt(clientX, clientY),
      paneScreenRect: (pane) => targetHandle()?.paneScreenRect(pane) ?? null,
      containerRect: () => targetHandle()?.containerRect() ?? null,
      gridSize: () => targetHandle()?.gridSize() ?? null,
      redraw: () => targetHandle()?.redraw(),
      beginVisualHandoff: () => {
        if (nativeWindow) {
          for (const pid of collectPaneIds(nativeWindow.layout)) {
            paneRefs.current[pid]?.beginVisualHandoff()
          }
          return
        }
        singleRef.current?.beginVisualHandoff()
      },
    }))

    if (!nativeWindow) {
      // Wait for initial /windows layout lookup so native sessions mount directly into SplitTree
      // instead of spinning up a fallback single-pane WebSocket just to unmount it milliseconds later.
      if (layoutLoading) {
        return <div className="tt-native-pane-slot" data-layout-loading="true" style={{ background: 'var(--xterm-bg)' }} />
      }
      return (
        <div className="tt-native-pane-slot">
          <Term
            ref={singleRef}
            name={name}
            fontSize={fontSize}
            active={active}
            viewportActive={viewportActive}
            onStatus={onStatus}
            onLayoutChange={scheduleLayoutRefresh}
            onRevived={onRevived}
            onContextMenu={(e) => onContextMenu?.(e)}
            onSelectionMenu={(e) => onSelectionMenu?.(e)}
            onPaste={() => onPaste?.()}
            onImagePaste={(files) => onImagePaste?.(files)}
          />
        </div>
      )
    }

    const windows = layoutState?.windows ?? []

    return (
      <div className="tt-native-split-workspace">
        {windows.length > 1 && (
          <div className="tt-win-strip" role="tablist" aria-label={t('terminal.windowListLabel')}>
            {windows.map((w) => {
              const isCurrent = w.id === nativeWindow.id
              return (
                <button
                  key={w.id}
                  type="button"
                  role="tab"
                  aria-selected={isCurrent}
                  className={`tt-win-tab${isCurrent ? ' active' : ''}`}
                  onClick={() => onSelectWindow?.(w.id)}
                >
                  {t('terminal.menu.windowItem', { index: w.index, name: w.name })}
                </button>
              )
            })}
            <button
              type="button"
              className="tt-win-add"
              aria-label={t('terminal.menu.newWindow')}
              title={t('terminal.menu.newWindow')}
              onClick={() => onNewWindow?.()}
            >
              <PlusIcon size={13} />
            </button>
          </div>
        )}
        <div className="tt-native-split-body">
          {nativeWindows.map((win) => {
            const isCurrent = win.id === nativeWindow.id
            const winPaneCount = collectPaneIds(win.layout).length
            const effectiveWin: WindowLayout = isCurrent
              ? { ...win, activePaneId: currentPaneId || win.activePaneId }
              : win
            const isWindowVisible = isCurrent && active
            return (
              <div
                key={win.id}
                data-window-id={win.id}
                style={{
                  position: 'absolute',
                  inset: 0,
                  // Inherit visibility/pointer-events instead of forcing visible/auto so an inactive
                  // TerminalPane tab's visibility:hidden cannot be overridden by a child window.
                  visibility: isWindowVisible ? 'inherit' : 'hidden',
                  pointerEvents: isWindowVisible ? 'inherit' : 'none',
                  zIndex: isCurrent ? 1 : 0,
                }}
              >
                <SplitTree
                  window={effectiveWin}
                  onFocusPane={handleFocusPane}
                  onResizeSplit={(nodeId, ratio, expectedVersion) =>
                    onResizeSplit?.(win.id, nodeId, ratio, expectedVersion)
                  }
                  renderPane={(paneId, isFocused) => {
                    const preferWebgl = winPaneCount <= MAX_WEBGL_PANES || isFocused || recentPanes.includes(paneId)
                    return (
                      <div className="tt-native-pane-slot">
                        <Term
                          key={paneId}
                          ref={(h) => {
                            if (h) paneRefs.current[paneId] = h
                            else delete paneRefs.current[paneId]
                          }}
                          name={name}
                          paneId={paneId}
                          fontSize={fontSize}
                          active={active && isCurrent}
                          viewportActive={(viewportActive ?? active) && isCurrent}
                          focused={active && isCurrent && isFocused}
                          preferWebgl={preferWebgl}
                          onStatus={isCurrent && isFocused ? onStatus : undefined}
                          onLayoutChange={scheduleLayoutRefresh}
                          onRevived={onRevived}
                          onContextMenu={(e) => {
                            handleFocusPane(paneId)
                            onContextMenu?.({ ...e, paneId })
                          }}
                          onSelectionMenu={(e) => {
                            handleFocusPane(paneId)
                            onSelectionMenu?.({ ...e, paneId })
                          }}
                          onPaste={() => {
                            handleFocusPane(paneId)
                            onPaste?.(paneId)
                          }}
                          onImagePaste={(files) => {
                            handleFocusPane(paneId)
                            onImagePaste?.(files, paneId)
                          }}
                        />
                      </div>
                    )
                  }}
                />
              </div>
            )
          })}
        </div>
      </div>
    )
  },
)

export default NativeSplitWorkspace
