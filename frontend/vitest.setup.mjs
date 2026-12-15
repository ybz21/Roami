import { createRequire } from 'node:module'

const ANTD_PATCHED = Symbol.for('roami.vitest.antdCssPatched')

// Only touch browser/Ant Design internals in jsdom component tests; pure node tests skip this.
if (typeof window !== 'undefined' && typeof document !== 'undefined') {
  // Silence jsdom's unimplemented pseudo-element getComputedStyle stderr stack traces triggered by
  // rc-util scrollbar measurements in Modal/Popconfirm/Drawer tests.
  if (typeof window.getComputedStyle === 'function') {
    const nativeGetComputedStyle = window.getComputedStyle.bind(window)
    window.getComputedStyle = (elt, _pseudoElt) => nativeGetComputedStyle(elt)
  }

  // Ant Design v5 compiles and injects tens of thousands of CSS rules into jsdom <style> tags on
  // every test mount/unmount cycle via CommonJS require('@ant-design/cssinjs'). Parsing those
  // sheets and matching selectors during Testing Library's getByRole/getComputedStyle queries
  // dominates jsdom CPU time. Patch the shared CJS module cache once per worker thread while
  // keeping all React markup, class names, ARIA roles, and theme tokens intact.
  if (!process[ANTD_PATCHED]) {
    process[ANTD_PATCHED] = true
    const require = createRequire(import.meta.url)
    const styleRegister = require('@ant-design/cssinjs/lib/hooks/useStyleRegister')
    const passthrough = node => node
    styleRegister.default = () => passthrough
    const dynamicCSS = require('rc-util/lib/Dom/dynamicCSS')
    const noopStyle = { setAttribute() {}, remove() {} }
    dynamicCSS.updateCSS = () => noopStyle
    dynamicCSS.removeCSS = () => {}
  }

  // Preserve display:none visibility semantics for Ant Design hidden overlays/panes so
  // Testing Library's role/accessibility queries ignore closed dropdowns and inactive tabs.
  const visibilityStyle = document.createElement('style')
  visibilityStyle.textContent =
    '.ant-dropdown-hidden,.ant-select-dropdown-hidden,.ant-tooltip-hidden,.ant-popover-hidden,.ant-tabs-tabpane-hidden,[hidden]{display:none!important}'
  document.head.appendChild(visibilityStyle)
}
