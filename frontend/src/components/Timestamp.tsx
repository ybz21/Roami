const pad2 = (n: number) => String(n).padStart(2, '0')

export type TimestampValue = string | number | Date

function toValidDate(value?: TimestampValue | null): Date | null {
  if (value === undefined || value === null || value === '') return null
  if (typeof value === 'number' && !Number.isFinite(value)) return null
  const d = value instanceof Date ? value : new Date(value)
  return isNaN(d.getTime()) ? null : d
}

// 当天展示 HH:mm:ss，非当天展示 YYYY-MM-DD HH:mm:ss（解析失败返回空）
export function formatTimestamp(value?: TimestampValue | null, now: Date = new Date()): string {
  const d = toValidDate(value)
  if (!d) return ''
  const time = `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`
  const sameDay =
    d.getFullYear() === now.getFullYear()
    && d.getMonth() === now.getMonth()
    && d.getDate() === now.getDate()
  if (sameDay) return time
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${time}`
}

export function Timestamp({
  value,
  now,
  className,
  title,
}: {
  value?: TimestampValue | null
  now?: Date
  className?: string
  title?: string
}) {
  const d = toValidDate(value)
  if (!d) return null
  const dateTime = typeof value === 'string' ? value : d.toISOString()
  return <time className={className} dateTime={dateTime} title={title}>{formatTimestamp(d, now)}</time>
}

export default Timestamp
