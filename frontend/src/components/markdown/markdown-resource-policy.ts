import { createContext } from 'react'

export const RestrictedMarkdown = createContext(false)

export function restrictedMarkdownLink(href: string): string | undefined {
  if (/^(?:https?:\/\/[^/\\\s]|mailto:|#)/i.test(href)) return href
  if (/^(?:\/n\/[\w-]+)?\/api\/agent\/artifacts\/[\w-]+\/content(?:\?dl=1)?$/.test(href)) return href
}
