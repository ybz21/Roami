import OpenCodeChat, { type TranscriptChatProps } from './OpenCodeChat'

export default function MCodeChat(props: TranscriptChatProps) {
  return <OpenCodeChat {...props} agent="mcode" />
}
