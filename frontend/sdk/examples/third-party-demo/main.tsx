import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './App'

declare global {
  namespace JSX {
    interface IntrinsicElements {
      'roami-agent-studio': Record<string, unknown>
    }
  }
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
