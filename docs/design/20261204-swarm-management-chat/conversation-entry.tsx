import { useLayoutEffect, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { createRoot, type Root } from 'react-dom/client'
import { ConfigProvider, Dropdown, theme } from 'antd'
import ConversationComposer from '../../../frontend/src/components/chat/ConversationComposer'
import { ChevronDown, CloseIcon, FileTextIcon, MicrophoneIcon, PlusIcon } from '../../../frontend/src/icons'
import '../../../frontend/src/styles/composer.css'

type Properties = {
  key: string
  value: string
  model: string
  effort?: string
  label: string
  placeholder: string
  sendLabel: string
  blocked: string
  files: string[]
  light: boolean
  onChange: (value: string) => void
  onFiles: (files: string[]) => void
  onSend: () => boolean
  onModel: () => void
  onEffort: (effort: string) => void
  onVoice: () => void
}

function PreviewComposer({ data }: { data: Properties }) {
  const input = useRef<HTMLInputElement>(null)
  const [value, setValue] = useState(data.value)
  const [files, setFiles] = useState(data.files)
  const [effort, setEffort] = useState(data.effort)
  useLayoutEffect(() => { setValue(data.value); setFiles(data.files); setEffort(data.effort) }, [data])
  const editFiles = (next: string[]) => {
    setFiles(next)
    data.onFiles(next)
  }

  return <ConfigProvider theme={{ algorithm: data.light ? theme.defaultAlgorithm : theme.darkAlgorithm }}>
    <input ref={input} type="file" multiple hidden aria-label="选择附件" onChange={event => {
      editFiles([...files, ...Array.from(event.target.files || [], file => file.name)])
      event.target.value = ''
    }} />
    <ConversationComposer id={'chat-text-' + data.key} value={value} onChange={next => { setValue(next); data.onChange(next) }}
      label={data.label} placeholder={data.placeholder} maxLength={8000} hasAttachments={files.length > 0}
      onPaste={event => {
        const pasted = Array.from(event.clipboardData.files, file => file.name)
        if (pasted.length) { event.preventDefault(); editFiles([...files, ...pasted]) }
      }}
      attachments={files.length > 0 && <div className="preview-attachments">{files.map((file, index) =>
        <div className="preview-attachment" key={index}><FileTextIcon /><span>{file}</span>
          <button type="button" className="tt-pill ico" aria-label={'移除 ' + file} onClick={() => editFiles(files.filter((_, item) => item !== index))}><CloseIcon /></button>
        </div>)}</div>}
      leading={<button className="tt-pill ico" type="button" aria-label="添加附件" onClick={() => input.current?.click()}><PlusIcon /></button>}
      settings={<>
        {data.model && <Dropdown trigger={['click']} placement="topLeft" menu={{ items: [
          { key: 'scope', label: '当前会话模型 · ' + data.model, disabled: true },
          { key: 'record', label: '查看模型记录' },
        ], onClick: data.onModel }}>
          <button className="tt-pill conversation-model" type="button" aria-label="查看会话模型"><span>{data.model}</span><ChevronDown /></button>
        </Dropdown>}
        {effort && <Dropdown trigger={['click']} placement="topLeft" menu={{ selectable: true, selectedKeys: [effort], items: [
          { key: 'scope', label: '本会话推理强度（样例）', disabled: true },
          ...['低', '中', '高'].map(key => ({ key, label: key })),
        ], onClick: ({ key }) => { setEffort(key); data.onEffort(key) } }}>
          <button className="tt-pill conversation-thinking" type="button" aria-label={'推理强度 · ' + effort}><span>{effort}</span></button>
        </Dropdown>}
      </>}
      voice={<button className="tt-pill ico tt-mic" type="button" aria-label="语音输入" onClick={data.onVoice}><MicrophoneIcon /></button>}
      status={data.blocked && <p className="composer-hint">{data.blocked}</p>}
      send={{ label: data.sendLabel, disabled: Boolean(data.blocked), onClick: () => {
        if (data.onSend()) { setValue(''); setFiles([]) }
      } }} />
  </ConfigProvider>
}

let rendered: { node: HTMLElement; root: Root } | undefined
export function mount(node: HTMLElement | null, data?: Properties) {
  if (!node || !data) {
    if (!rendered) return
    rendered.root.unmount()
    rendered = undefined
    return
  }
  if (!rendered) rendered = { node, root: createRoot(node) }
  else if (rendered.node !== node) {
    rendered.node.dataset.composer = node.dataset.composer
    node.replaceWith(rendered.node)
  }
  const root = rendered.root
  flushSync(() => root.render(<PreviewComposer key={data.key} data={data} />))
}
