import { RoamiAgentStudio, type RoamiAgentStudioProps } from './RoamiAgentStudio'

/** Compact embeddable Agent chat panel (hides file tree and terminal by default). */
export function RoamiAgentChat(props: RoamiAgentStudioProps) {
  return (
    <RoamiAgentStudio
      {...props}
      features={{
        terminal: false,
        fileExplorer: false,
        folderUpload: false,
        skillDrawer: true,
        serverConfig: true,
        ...props.features,
      }}
    />
  )
}
