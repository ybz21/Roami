import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { CheckIcon, ChevronLeft, ChevronRight, CityIcon, CloseIcon, PlusIcon } from '../../icons'
import { useLayout } from '../../layout'
import { usePreferences } from '../../preferences'
import { usePageEffect } from '../../page-activity'
import { activityCalendar, activityLevel, dayKey, monthCalendarCells, parseDayKey, type ActivityEvent } from './activity-calendar'
import DayFootprints from './DayFootprints'
import './home-calendar.css'

type ActivitySnapshot = {
  commits: { oid: string; at: number }[]
  usage?: ActivityEvent[]
  commitHistoryFailed?: boolean
  recordingFailed?: boolean
  repositories?: number
  failed?: number
}

type DailyTodo = {
  id: string
  day: string
  title: string
  done: boolean
  dispatched?: boolean
  createdAt: number
  doneAt?: number
}

type DaySummary = { total: number; done: number; hasNote?: boolean }

type JournalResponse = {
  summary: Record<string, DaySummary>
  day?: string
  todos?: DailyTodo[]
  note?: string
}

export default function HomeCalendarPanel({ onDispatchTodo }: { onDispatchTodo?: (prompt: string) => void }) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const [prefs] = usePreferences()
  const [now] = useState(() => new Date())
  const todayKey = useMemo(() => dayKey(now), [now])
  const [selected, setSelected] = useState(todayKey)
  const [monthCursor, setMonthCursor] = useState(() => ({ year: now.getFullYear(), month: now.getMonth() }))
  const [view, setView] = useState<'month' | 'year'>('month')

  const [activity, setActivity] = useState<ActivitySnapshot | null>(null)
  const [activityError, setActivityError] = useState(false)
  const [summary, setSummary] = useState<Record<string, DaySummary>>({})
  const [todos, setTodos] = useState<DailyTodo[]>([])
  const [note, setNote] = useState('')
  const [noteStatus, setNoteStatus] = useState<'idle' | 'saving' | 'saved' | 'error'>('idle')
  const [todoDraft, setTodoDraft] = useState('')
  const [journalError, setJournalError] = useState(false)
  const [savingTodo, setSavingTodo] = useState(false)

  const noteTimer = useRef<number | null>(null)
  const yearScrollRef = useRef<HTMLDivElement>(null)

  const loadActivity = useCallback(async (signal?: AbortSignal) => {
    try {
      const res = await api('GET', '/activity/daily', undefined, signal ? { signal } : undefined)
      if (!signal?.aborted) {
        setActivity(res.data)
        setActivityError(false)
      }
    } catch {
      if (!signal?.aborted) setActivityError(true)
    }
  }, [])

  const loadJournal = useCallback(async (day: string, signal?: AbortSignal) => {
    try {
      const res = await api('GET', `/activity/journal?date=${encodeURIComponent(day)}`, undefined, signal ? { signal } : undefined)
      if (signal?.aborted) return
      const data = (res.data || {}) as JournalResponse
      setSummary(data.summary || {})
      setTodos(data.todos || [])
      setNote(data.note || '')
      setNoteStatus('idle')
      setJournalError(false)
    } catch {
      if (!signal?.aborted) setJournalError(true)
    }
  }, [])

  usePageEffect(() => {
    const controller = new AbortController()
    const update = () => void loadActivity(controller.signal)
    update()
    const timer = window.setInterval(update, 60000)
    window.addEventListener('roam:footprints-updated', update)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      window.removeEventListener('roam:footprints-updated', update)
    }
  }, [loadActivity])

  useEffect(() => {
    const controller = new AbortController()
    void loadJournal(selected, controller.signal)
    return () => controller.abort()
  }, [loadJournal, selected])

  useEffect(() => {
    if (view === 'year' && yearScrollRef.current) {
      yearScrollRef.current.scrollLeft = yearScrollRef.current.scrollWidth
    }
  }, [view, Boolean(activity)])

  useEffect(() => () => {
    if (noteTimer.current !== null) window.clearTimeout(noteTimer.current)
  }, [])

  const calendar = useMemo(() => {
    const events: ActivityEvent[] = [
      ...(activity?.usage || []),
      ...(activity?.commits || []).map((c) => ({ at: c.at, commits: 1 })),
    ]
    return activityCalendar(events, now)
  }, [activity, now])

  const dayMap = useMemo(() => new Map(calendar.days.map((d) => [d.key, d])), [calendar.days])
  const monthCells = useMemo(() => monthCalendarCells(monthCursor.year, monthCursor.month), [monthCursor.year, monthCursor.month])
  const weekdays = useMemo(() => Array.from({ length: 7 }, (_, i) => new Intl.DateTimeFormat(locale, { weekday: 'narrow' }).format(new Date(2023, 0, 1 + i))), [locale])
  const monthLabel = useMemo(() => new Intl.DateTimeFormat(locale, { year: 'numeric', month: 'long' }).format(new Date(monthCursor.year, monthCursor.month, 1)), [locale, monthCursor.year, monthCursor.month])
  const selectedDate = useMemo(() => parseDayKey(selected), [selected])
  const dateFormat = useMemo(() => new Intl.DateTimeFormat(locale, { year: 'numeric', month: 'short', day: 'numeric', weekday: 'short' }), [locale])
  const selectedDateLabel = useMemo(() => dateFormat.format(selectedDate), [dateFormat, selectedDate])
  const selectedActivity = dayMap.get(selected)
  const numberFormat = useMemo(() => new Intl.NumberFormat(locale), [locale])
  const fmtNum = useCallback((n: number) => numberFormat.format(n), [numberFormat])
  const dayLabel = useCallback((date: Date, info?: { dialogues: number; tasks: number; commits: number }) => (
    t('activity.dayUsage', {
      date: dateFormat.format(date),
      dialogues: fmtNum(info?.dialogues || 0),
      tasks: fmtNum(info?.tasks || 0),
      commits: fmtNum(info?.commits || 0),
    })
  ), [dateFormat, fmtNum, t])

  const shiftMonth = (delta: number) => {
    setMonthCursor((cur) => {
      const next = new Date(cur.year, cur.month + delta, 1)
      return { year: next.getFullYear(), month: next.getMonth() }
    })
  }

  const jumpToday = () => {
    setSelected(todayKey)
    setMonthCursor({ year: now.getFullYear(), month: now.getMonth() })
  }

  const selectDay = (key: string) => {
    setSelected(key)
    const d = parseDayKey(key)
    setMonthCursor({ year: d.getFullYear(), month: d.getMonth() })
  }

  const addTodo = async () => {
    const title = todoDraft.trim()
    if (!title || savingTodo) return
    setSavingTodo(true)
    try {
      await api('POST', '/activity/todos', { day: selected, title })
      setTodoDraft('')
      await loadJournal(selected)
    } catch {
      setJournalError(true)
    } finally {
      setSavingTodo(false)
    }
  }

  const toggleTodo = async (todo: DailyTodo) => {
    try {
      await api('PATCH', `/activity/todos/${encodeURIComponent(todo.id)}`, { done: !todo.done })
      await loadJournal(selected)
    } catch {
      setJournalError(true)
    }
  }

  const deleteTodo = async (id: string) => {
    try {
      await api('DELETE', `/activity/todos/${encodeURIComponent(id)}`)
      await loadJournal(selected)
    } catch {
      setJournalError(true)
    }
  }

  const dispatchTodo = async (todo: DailyTodo) => {
    if (!onDispatchTodo) return
    onDispatchTodo(t('agent.calendar.todoDispatchPrompt', { title: todo.title }))
    if (!todo.dispatched) {
      try {
        await api('PATCH', `/activity/todos/${encodeURIComponent(todo.id)}`, { dispatched: true })
        await loadJournal(selected)
      } catch {
        setJournalError(true)
      }
    }
  }

  const handleNoteChange = (value: string) => {
    setNote(value)
    setNoteStatus('saving')
    if (noteTimer.current !== null) window.clearTimeout(noteTimer.current)
    const targetDay = selected
    noteTimer.current = window.setTimeout(async () => {
      try {
        await api('PUT', `/activity/notes/${encodeURIComponent(targetDay)}`, { content: value })
        setNoteStatus('saved')
        void loadJournal(targetDay)
      } catch {
        setNoteStatus('error')
      }
    }, 500)
  }

  const doneCount = todos.filter((item) => item.done).length
  const allDone = todos.length > 0 && doneCount === todos.length

  return (
    <section className="home-calendar" aria-label={t('agent.calendar')}>
      <div className="home-calendar-head">
        <div className="home-calendar-nav">
          {view === 'month' && (
            <>
              <button type="button" className="tt-act" aria-label={t('agent.calendar.prevMonth')} onClick={() => shiftMonth(-1)}><ChevronLeft size={16} /></button>
              <span className="home-calendar-month">{monthLabel}</span>
              <button type="button" className="tt-act" aria-label={t('agent.calendar.nextMonth')} onClick={() => shiftMonth(1)}><ChevronRight size={16} /></button>
              <button type="button" className="tt-act home-calendar-today-btn" onClick={jumpToday}>{t('agent.calendar.today')}</button>
            </>
          )}
          {view === 'year' && <span className="home-calendar-month">{t('activity.year')}</span>}
        </div>
        <div className="home-calendar-head-right">
          {prefs.townEntryEnabled && !phone && (
            <a href="#/town" className="tt-act home-calendar-town-btn" aria-label={t('town.shortTitle')}>
              <CityIcon size={14} />
              <span>{t('town.shortTitle')}</span>
            </a>
          )}
          <div className="home-calendar-switch" role="tablist" aria-label={t('agent.calendar')}>
            <button type="button" role="tab" aria-selected={view === 'month'} className={view === 'month' ? 'active' : ''} onClick={() => setView('month')}>{t('agent.calendar.month')}</button>
            <button type="button" role="tab" aria-selected={view === 'year'} className={view === 'year' ? 'active' : ''} onClick={() => setView('year')}>{t('agent.calendar.year')}</button>
          </div>
        </div>
      </div>

      {activity && (
        <div className="home-calendar-overview">
          <span>{t('activity.usageSummary', { dialogues: fmtNum(calendar.totals.dialogues), tasks: fmtNum(calendar.totals.tasks), commits: fmtNum(calendar.totals.commits) })}</span>
          <span className="home-calendar-streak">{t('activity.streakSummary', { count: fmtNum(calendar.current) })}</span>
        </div>
      )}

      {activityError && (
        <div role="alert" className="home-calendar-error">
          <span>{t('agent.calendar.loadFailed')}</span>
          <button type="button" className="tt-act" onClick={() => void loadActivity()}>{t('inbox.retry')}</button>
        </div>
      )}

      {view === 'month' ? (
        <>
          <div className="home-calendar-weekdays" aria-hidden="true">
            {weekdays.map((label, idx) => <span key={idx}>{label}</span>)}
          </div>
          <div className="home-calendar-grid">
            {monthCells.map((date, idx) => {
              if (!date) return <span className="home-calendar-blank" key={`b-${idx}`} />
              const key = dayKey(date)
              const info = dayMap.get(key)
              const level = info ? activityLevel(info.count, calendar.thresholds) : 0
              const js = summary[key]
              const isSelected = key === selected
              const isToday = key === todayKey
              const label = dayLabel(date, info)
              return (
                <button
                  type="button"
                  key={key}
                  className={`home-calendar-cell level-${level}${isSelected ? ' is-selected' : ''}${isToday ? ' is-today' : ''}`}
                  aria-pressed={isSelected}
                  aria-label={label}
                  title={label}
                  onClick={() => setSelected(key)}
                >
                  {js && js.total > 0 && <span className={`home-calendar-dot ${js.done === js.total ? 'is-done' : 'is-pending'}`} aria-hidden="true" />}
                  <span>{date.getDate()}</span>
                </button>
              )
            })}
          </div>
        </>
      ) : (
        <div className="home-calendar-year-scroll" ref={yearScrollRef}>
          <div className="home-calendar-year-weeks">
            {calendar.weeks.map((week, wi) => (
              <div className="home-calendar-year-week" key={wi}>
                {week.map((day, di) => !day ? (
                  <span className="home-calendar-year-blank" key={di} />
                ) : (
                  <button
                    type="button"
                    key={day.key}
                    className={`home-calendar-year-cell level-${activityLevel(day.count, calendar.thresholds)}${day.key === selected ? ' is-selected' : ''}`}
                    aria-label={dayLabel(day.date, day)}
                    title={dayLabel(day.date, day)}
                    aria-pressed={day.key === selected}
                    onClick={() => selectDay(day.key)}
                  />
                ))}
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="home-calendar-legend">
        <span>{selectedDateLabel}</span>
        <span className="home-calendar-legend-scale" aria-hidden="true">
          <span>{t('activity.less')}</span>
          {[0, 1, 2, 3, 4].map((lvl) => <i key={lvl} className={`level-${lvl}`} />)}
          <span>{t('activity.more')}</span>
        </span>
      </div>

      <div className="home-calendar-detail">
        <div className="home-calendar-metrics">
          <div className="home-calendar-metric">
            <span>{t('activity.dialogues')}</span>
            <b>{fmtNum(selectedActivity?.dialogues || 0)}</b>
          </div>
          <div className="home-calendar-metric">
            <span>{t('activity.tasks')}</span>
            <b>{fmtNum(selectedActivity?.tasks || 0)}</b>
          </div>
          <div className="home-calendar-metric">
            <span>{t('activity.commits')}</span>
            <b>{fmtNum(selectedActivity?.commits || 0)}</b>
          </div>
        </div>

        <div className="home-calendar-block">
          <div className="home-calendar-subhead">
            <h4>{t('agent.calendar.todos')}</h4>
            {todos.length > 0 && <span>{t('agent.calendar.todoProgress', { done: doneCount, total: todos.length })}</span>}
          </div>
          <div className="home-calendar-todo-add">
            <input
              type="text"
              value={todoDraft}
              placeholder={t('agent.calendar.todoPlaceholder')}
              aria-label={t('agent.calendar.todoPlaceholder')}
              onChange={(e) => setTodoDraft(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') void addTodo() }}
            />
            <button type="button" className="tt-act" disabled={!todoDraft.trim() || savingTodo} onClick={() => void addTodo()}>
              <PlusIcon size={14} />
              <span>{t('agent.calendar.todoAdd')}</span>
            </button>
          </div>
          {journalError && <p role="alert" className="home-calendar-error-inline">{t('agent.calendar.saveFailed')}</p>}
          {todos.length === 0 ? (
            <p className="home-calendar-empty">{t('agent.calendar.todoEmpty')}</p>
          ) : (
            <ul className="home-calendar-todo-list">
              {todos.map((todo) => (
                <li key={todo.id} className={`home-calendar-todo-item${todo.done ? ' is-done' : ''}`}>
                  <button
                    type="button"
                    className={`home-calendar-check${todo.done ? ' is-checked' : ''}`}
                    aria-label={t('agent.calendar.todoToggle')}
                    aria-pressed={todo.done}
                    onClick={() => void toggleTodo(todo)}
                  >
                    {todo.done && <CheckIcon size={12} />}
                  </button>
                  <span className="home-calendar-todo-title">{todo.title}</span>
                  <div className="home-calendar-todo-actions">
                    {!todo.done && onDispatchTodo && (
                      <button type="button" className="tt-act home-calendar-dispatch" onClick={() => void dispatchTodo(todo)}>
                        {t(todo.dispatched ? 'agent.calendar.todoDispatched' : 'agent.calendar.todoDispatch')}
                      </button>
                    )}
                    <button type="button" className="tt-act home-calendar-del" aria-label={t('agent.calendar.todoDelete')} onClick={() => void deleteTodo(todo.id)}>
                      <CloseIcon size={13} />
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          )}
          {allDone && <p className="home-calendar-all-done"><CheckIcon size={13} /><span>{t('agent.calendar.todoAllDone')}</span></p>}
        </div>

        <div className="home-calendar-block">
          <DayFootprints date={selectedDate} revision={selectedActivity?.count || 0} />
        </div>

        <div className="home-calendar-block">
          <div className="home-calendar-subhead">
            <h4>{t('agent.calendar.note')}</h4>
            {noteStatus === 'saving' && <span>{t('agent.calendar.noteSaving')}</span>}
            {noteStatus === 'saved' && <span>{t('agent.calendar.noteSaved')}</span>}
            {noteStatus === 'error' && <span className="is-error">{t('agent.calendar.saveFailed')}</span>}
          </div>
          <textarea
            className="home-calendar-note"
            value={note}
            rows={3}
            placeholder={t('agent.calendar.notePlaceholder')}
            aria-label={t('agent.calendar.note')}
            onChange={(e) => handleNoteChange(e.target.value)}
          />
        </div>

        {activity && (
          <details className="home-calendar-counting">
            <summary>{t('activity.countingDetails')}<ChevronRight size={14} /></summary>
            <div className="home-calendar-stats">
              {([
                [calendar.totals.dialogues, 'activity.dialogues'],
                [calendar.totals.tasks, 'activity.tasks'],
                [calendar.totals.commits, 'activity.commits'],
                [calendar.active, 'activity.active'],
                [calendar.current, 'activity.streak'],
                [calendar.longest, 'activity.longest'],
              ] as const).map(([value, key]) => (
                <div key={key}><b>{fmtNum(value)}</b><span>{t(key)}</span></div>
              ))}
            </div>
            <p className="home-calendar-scope">
              {t('activity.usageScope')}{' '}{t('activity.colorScope')}{' '}{t('activity.scope', { count: fmtNum(activity.repositories || 0) })}
              {!!activity.failed && <span role="status"> {t('activity.partial', { count: fmtNum(activity.failed) })}</span>}
            </p>
          </details>
        )}
      </div>
    </section>
  )
}
