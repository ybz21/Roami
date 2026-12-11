import { RoamiAgentStudio, type RoamiAgentStudioProps } from './RoamiAgentStudio'

/** Compact embeddable Agent panel (hides file tree by default, preserves Terminal/Rendered toggle, file upload & voice). */
export function RoamiAgentChat(props: RoamiAgentStudioProps) {
  return (
    <RoamiAgentStudio
      {...props}
      features={{
        terminal: true,
        fileExplorer: false,
        folderUpload: false,
        fileUpload: true,
        voiceInput: true,
        skillDrawer: true,
        serverConfig: true,
        ...props.features,
      }}
    />
  )
}
