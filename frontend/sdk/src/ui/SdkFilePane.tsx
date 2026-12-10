import { useRef, useState } from 'react'
import type { FolderMount, WorkspaceFileContent, WorkspaceFileInfo } from '../client'
import { ChevronLeftIcon, CloseIcon, FileIcon, FolderIcon, UploadIcon } from './icons'

export interface SdkFilePaneProps {
  files: WorkspaceFileInfo[]
  folders: FolderMount[]
  allowUpload: boolean
  onUploadDirectory: (files: FileList) => void
  onUploadFiles: (files: FileList) => void
  onInsertMention: (token: string) => void
  onReadFile: (path: string) => Promise<WorkspaceFileContent>
  onClose?: () => void
  previewPath?: string | null
  onClearPreview?: () => void
  zh: boolean
}

export function SdkFilePane({
  files,
  folders,
  allowUpload,
  onUploadDirectory,
  onUploadFiles,
  onInsertMention,
  onReadFile,
  onClose,
  previewPath,
  onClearPreview,
  zh,
}: SdkFilePaneProps) {
  const dirInputRef = useRef<HTMLInputElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const [activeFile, setActiveFile] = useState<WorkspaceFileContent | null>(null)
  const [loadingPath, setLoadingPath] = useState<string | null>(null)
  const [previewErr, setPreviewErr] = useState<string | null>(null)

  const openPreview = async (path: string) => {
    setLoadingPath(path)
    setPreviewErr(null)
    try {
      const data = await onReadFile(path)
      setActiveFile(data)
    } catch (err) {
      setPreviewErr(err instanceof Error ? err.message : String(err))
      setActiveFile({ path, size: 0, truncated: false, isBinary: false, content: '' })
    } finally {
      setLoadingPath(null)
    }
  }

  // Allow parent (e.g. clicking a path inside a ToolCallCard) to open a file preview directly.
  if (previewPath && previewPath !== activeFile?.path && previewPath !== loadingPath) {
    void openPreview(previewPath)
  }

  const closePreview = () => {
    setActiveFile(null)
    setPreviewErr(null)
    onClearPreview?.()
  }

  return (
    <aside className="roami-sdk-files" aria-label={zh ? '右侧工作区文件' : 'Workspace files'}>
      {activeFile ? (
        <>
          {/* Back button starts the title bar per AGENTS.md */}
          <div className="roami-sdk-pane-head">
            <div className="roami-sdk-bar-group" style={{ minWidth: 0 }}>
              <button
                type="button"
                className="roami-sdk-back-btn"
                aria-label={zh ? '返回文件列表' : 'Back to file list'}
                onClick={closePreview}
              >
                <ChevronLeftIcon />
              </button>
              <span className="roami-sdk-path" title={activeFile.path} style={{ maxWidth: '100%' }}>
                {activeFile.path}
              </span>
            </div>
            <button
              type="button"
              className="roami-sdk-chip"
              onClick={() => onInsertMention(`@${activeFile.path}`)}
            >
              @
            </button>
          </div>
          <div className="roami-sdk-scroll">
            {loadingPath ? (
              <div className="roami-sdk-empty-hint">{zh ? '正在读取文件…' : 'Loading file…'}</div>
            ) : previewErr ? (
              <div className="roami-sdk-empty-hint" style={{ color: 'var(--danger)' }}>
                {previewErr}
              </div>
            ) : activeFile.isBinary ? (
              <div className="roami-sdk-empty-hint">
                {zh ? `二进制文件（${activeFile.size} 字节），暂不支持文本预览。` : `Binary file (${activeFile.size} bytes).`}
              </div>
            ) : (
              <>
                <pre className="roami-sdk-pre">{activeFile.content || (zh ? '（空文件）' : '(empty file)')}</pre>
                {activeFile.truncated && (
                  <div className="roami-sdk-empty-hint">
                    {zh ? '文件内容较长，已截断预览前 512 KB。' : 'Preview truncated at 512 KB.'}
                  </div>
                )}
              </>
            )}
          </div>
        </>
      ) : (
        <>
          <div className="roami-sdk-pane-head">
            <span>{zh ? '工作区文件' : 'Files'}</span>
            <div className="roami-sdk-bar-group">
              {allowUpload && (
                <>
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    style={{ display: 'none' }}
                    onChange={(e) => {
                      if (e.target.files?.length) {
                        onUploadFiles(e.target.files)
                        e.target.value = ''
                      }
                    }}
                  />
                  <input
                    ref={dirInputRef}
                    type="file"
                    multiple
                    style={{ display: 'none' }}
                    {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
                    onChange={(e) => {
                      if (e.target.files?.length) {
                        onUploadDirectory(e.target.files)
                        e.target.value = ''
                      }
                    }}
                  />
                  <button
                    type="button"
                    className="roami-sdk-chip"
                    aria-label={zh ? '上传文件到工作区' : 'Upload files'}
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <UploadIcon />
                  </button>
                  <button
                    type="button"
                    className="roami-sdk-chip"
                    onClick={() => dirInputRef.current?.click()}
                  >
                    {zh ? '目录' : 'Dir'}
                  </button>
                </>
              )}
              {onClose && (
                <button
                  type="button"
                  className="roami-sdk-back-btn"
                  aria-label={zh ? '收起文件面板' : 'Close files pane'}
                  onClick={onClose}
                >
                  <CloseIcon />
                </button>
              )}
            </div>
          </div>

          <div className="roami-sdk-scroll">
            <div className="roami-sdk-section-label">{zh ? '工作目录' : 'Working directory'}</div>
            {files.length === 0 ? (
              <div className="roami-sdk-empty-hint">
                {zh ? '暂无文件，可上传文件或切换目录' : 'No files yet'}
              </div>
            ) : (
              files.map((f) => (
                <div key={f.path} className="roami-sdk-row">
                  <button
                    type="button"
                    className="roami-sdk-row-label"
                    disabled={f.isDir}
                    onClick={() => {
                      if (!f.isDir) void openPreview(f.path)
                    }}
                  >
                    {f.isDir ? <FolderIcon /> : <FileIcon />}
                    <span className="roami-sdk-path" title={f.path}>
                      {f.path}
                    </span>
                  </button>
                  <button
                    type="button"
                    className="roami-sdk-chip"
                    aria-label={`Mention ${f.path}`}
                    onClick={() => onInsertMention(`@${f.path}`)}
                  >
                    @
                  </button>
                </div>
              ))
            )}

            {folders.length > 0 && (
              <>
                <div className="roami-sdk-section-label" style={{ marginTop: 10 }}>
                  {zh ? '挂载目录' : 'Mounted folders'}
                </div>
                {folders.map((fl) => (
                  <div key={fl.id || fl.alias} className="roami-sdk-row">
                    <span className="roami-sdk-row-label">
                      <FolderIcon />
                      <span className="roami-sdk-path" title={`${fl.alias}/`}>
                        {fl.alias}/
                      </span>
                    </span>
                    <span className="roami-sdk-bar-group">
                      <span className="roami-sdk-badge">{(fl.access || 'ro').toUpperCase()}</span>
                      <button
                        type="button"
                        className="roami-sdk-chip"
                        onClick={() => onInsertMention(`@${fl.alias}/`)}
                      >
                        @
                      </button>
                    </span>
                  </div>
                ))}
              </>
            )}
          </div>
        </>
      )}
    </aside>
  )
}
