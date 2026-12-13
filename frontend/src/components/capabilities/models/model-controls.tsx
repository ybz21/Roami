import { cloneElement, forwardRef, useId, useRef, useState, type ButtonHTMLAttributes, type ComponentProps, type InputHTMLAttributes, type ReactElement, type ReactNode, type TextareaHTMLAttributes } from 'react'
import { Checkbox as AntCheckbox, Dropdown as AntDropdown, Modal, Select as AntSelect, type SelectProps } from 'antd'
import { CheckIcon, ChevronDown } from '../../../icons'
import { useI18n } from '../../../i18n'
import './model-controls.css'

type ButtonProps = Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'type'> & {
  icon?: ReactNode
  loading?: boolean
  htmlType?: 'button' | 'submit'
  type?: 'primary' | 'default' | 'link' | 'text'
  size?: 'small' | 'middle'
  danger?: boolean
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function ModelButton({
  children, icon, loading, disabled, htmlType = 'button', type = 'default', size,
  danger, className = '', ...props
}, ref) {
  return <button {...props} ref={ref} type={htmlType} className={`tt-model-button ${className}`}
    data-kind={danger ? 'danger' : type} data-small={size === 'small' || undefined}
    data-icon-only={!children && !!icon || undefined} disabled={disabled || loading} aria-busy={loading || undefined}>
    {loading ? <span className="tt-model-spinner" aria-hidden="true" /> : icon}{children}
  </button>
})

const TextInput = forwardRef<HTMLInputElement, Omit<InputHTMLAttributes<HTMLInputElement>, 'prefix'> & { prefix?: ReactNode; allowClear?: boolean; onPressEnter?: (event: React.KeyboardEvent<HTMLInputElement>) => void; status?: string }>(({ prefix, allowClear, onPressEnter, status, className = '', ...props }, ref) => <span className={'tt-model-input-wrap ' + className} data-invalid={status === 'error' || undefined}>{prefix}<input {...props} ref={ref} type={props.type || (allowClear ? 'search' : 'text')} className="tt-model-input" aria-invalid={status === 'error' || props['aria-invalid']} onKeyDown={event => { props.onKeyDown?.(event); if (event.key === 'Enter') onPressEnter?.(event) }} /></span>)
TextInput.displayName = 'ModelInput'
const TextArea = (props: TextareaHTMLAttributes<HTMLTextAreaElement>) => <textarea {...props} className={'tt-model-input tt-model-textarea ' + (props.className || '')} />
const Password = forwardRef<HTMLInputElement, ComponentProps<typeof TextInput> & { visibilityToggle?: boolean }>(({ visibilityToggle: _visibilityToggle, ...props }, ref) => <TextInput {...props} ref={ref} type="password" />)
Password.displayName = 'ModelPassword'
export const Input = Object.assign(TextInput, { TextArea, Password })
export function InputNumber({ value, onChange, precision: _precision, ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange'> & { value?: number | null; onChange?: (value: number | null) => void; precision?: number }) { return <TextInput {...props} type="number" value={value ?? ''} onChange={event => onChange?.(event.target.value === '' ? null : Number(event.target.value))} /> }
// Render every option for assistive technology.
export function Select<T extends string | number = string>({
  className = '', classNames, virtual = false, loading, ...props
}: SelectProps<T>) {
  const popupClass = classNames?.popup?.root
  return <AntSelect<T> {...props} virtual={virtual} loading={loading} aria-busy={loading || undefined}
    className={`tt-model-select ${className}`} suffixIcon={loading ? undefined : <ChevronDown />}
    menuItemSelectedIcon={<CheckIcon />}
    classNames={{ ...classNames, popup: { ...classNames?.popup, root: ['tt-model-select-popup', popupClass].filter(Boolean).join(' ') } }} />
}

export function Checkbox({ className = '', ...props }: ComponentProps<typeof AntCheckbox>) {
  return <AntCheckbox {...props} className={`tt-model-check ${className}`} />
}

export function TabBar({ activeKey, items, onChange, className = '', label }: {
  activeKey: string
  items: { key: string; label: ReactNode }[]
  onChange: (key: string) => void
  className?: string
  label?: string
}) {
  return <div role="tablist" aria-label={label} className={`tt-model-tabs ${className}`}>{items.map((item, index) =>
    <button type="button" key={item.key} role="tab" aria-selected={item.key === activeKey}
      tabIndex={item.key === activeKey ? 0 : -1} className="tt-model-tab"
      onClick={() => onChange(item.key)} onKeyDown={event => {
        const last = items.length - 1
        const next = event.key === 'Home' ? 0 : event.key === 'End' ? last
          : event.key === 'ArrowLeft' ? (index || items.length) - 1
          : event.key === 'ArrowRight' ? (index + 1) % items.length : undefined
        if (next === undefined) return
        event.preventDefault()
        const sibling = event.currentTarget.parentElement?.children[next] as HTMLButtonElement | undefined
        sibling?.focus()
        onChange(items[next].key)
      }}>{item.label}</button>
  )}</div>
}

type MenuTrigger = ReactElement<ButtonHTMLAttributes<HTMLButtonElement>>
export function Dropdown({ children, menu, disabled, align }: {
  children: MenuTrigger
  menu: { items: { key: string; label: ReactNode }[]; onClick: (value: { key: string }) => void }
  disabled?: boolean
  align?: 'start' | 'center' | 'end'
}) {
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>()
  const id = useId()
  const placement = align === 'end' ? 'bottomRight' : align === 'center' ? 'bottom' : 'bottomLeft'
  return <AntDropdown autoFocus destroyOnHidden disabled={disabled} trigger={['click']} placement={placement}
    rootClassName="tt-model-menu" open={open && !disabled} onOpenChange={setOpen}
    menu={{ id, items: menu.items, onClick: ({ key }) => {
      trigger.current?.focus()
      menu.onClick({ key })
    } }}>
    {cloneElement(children, {
      'aria-haspopup': 'menu',
      'aria-expanded': open && !disabled,
      'aria-controls': open && !disabled ? id : undefined,
      onClick: event => {
        trigger.current = event.currentTarget
        children.props.onClick?.(event)
      },
      onKeyDown: event => {
        children.props.onKeyDown?.(event)
        if (event.defaultPrevented || disabled || event.key !== 'ArrowDown') return
        event.preventDefault()
        trigger.current = event.currentTarget
        setOpen(true)
      },
    })}
  </AntDropdown>
}

export function Popconfirm({ children, title, description, onConfirm, okText, cancelText,
  open: controlledOpen, onOpenChange, danger = true }: {
  children?: MenuTrigger
  title: ReactNode
  description?: ReactNode
  onConfirm: () => unknown
  okText?: string
  cancelText?: string
  open?: boolean
  onOpenChange?: (value: boolean) => void
  danger?: boolean
}) {
  const { t } = useI18n()
  const [busy, setBusy] = useState(false)
  const [localOpen, setLocalOpen] = useState(false)
  const [failed, setFailed] = useState(false)
  const cancelRef = useRef<HTMLButtonElement>(null)
  const descriptionId = useId()
  const open = controlledOpen ?? localOpen
  const setOpen = (next: boolean) => {
    if (!next) setFailed(false)
    if (controlledOpen === undefined) setLocalOpen(next)
    onOpenChange?.(next)
  }
  const confirm = async () => {
    setBusy(true)
    setFailed(false)
    try {
      const result = await onConfirm()
      if (result === false) setFailed(true)
      else setOpen(false)
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
    }
  }

  return <>
    {children && cloneElement(children, {
      'aria-haspopup': 'dialog',
      onClick: event => {
        children.props.onClick?.(event)
        if (!event.defaultPrevented) setOpen(true)
      },
    })}
    <Modal open={open} title={title} width="min(calc(100% - var(--sp-5) * 2), calc(var(--sp-5) * 20))"
      centered destroyOnHidden closable={false} maskClosable={false}
      keyboard={!busy} onCancel={() => setOpen(false)} className="tt-model-confirm"
      panelRef={panel => {
        if (!panel) return
        panel.setAttribute('role', 'alertdialog')
        if (description) panel.setAttribute('aria-describedby', descriptionId)
        else panel.removeAttribute('aria-describedby')
      }}
      afterOpenChange={visible => { if (visible) cancelRef.current?.focus() }}
      footer={() => <div className="tt-model-confirm-actions">
        <Button ref={cancelRef} disabled={busy} onClick={() => setOpen(false)}>{cancelText || t('common.cancel')}</Button>
        <Button type="primary" danger={danger} loading={busy} onClick={() => void confirm()}>{okText || t('common.confirm')}</Button>
      </div>}>
      {description && <div id={descriptionId} className="tt-model-confirm-description">{description}</div>}
      {failed && <p role="alert">{t('orchestration.actionFailed')}</p>}
    </Modal>
  </>
}
export function Alert({ message, action, type = 'error', ...props }: { message: ReactNode; action?: ReactNode; type?: string; role?: string }) { return <div className={'tt-model-alert tt-model-alert-' + type} role={props.role || (type === 'error' ? 'alert' : 'status')}><span>{message}</span>{action}</div> }
export function Spin({ size: _size }: { size?: string }) { const { t } = useI18n(); return <span className="tt-model-spinner" role="status" aria-label={t('common.loading')} /> }
export function Pagination({ current, total, pageSize, onChange }: { current: number; total: number; pageSize: number; onChange: (page: number) => void; size?: string; showSizeChanger?: boolean }) { const { t, locale } = useI18n(); return <nav className="tt-model-pagination" aria-label={t('orchestration.pages')}><Button disabled={current <= 1} onClick={() => onChange(current - 1)}>{t('orchestration.previous')}</Button><span>{new Intl.NumberFormat(locale).format(current)} / {new Intl.NumberFormat(locale).format(Math.ceil(total / pageSize))}</span><Button disabled={current * pageSize >= total} onClick={() => onChange(current + 1)}>{t('orchestration.next')}</Button></nav> }
