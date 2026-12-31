import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Disc, ChevronLeft, ChevronRight, Refresh } from '@appica/icons-react'
import { Button } from '@appica/ui-react/button'
import { Progress } from '@appica/ui-react/progress'
import { apiRequest } from '@/api/client'
import { AppSelect } from '@/components/common/app-select'
import { CheckboxField } from '@/components/common/checkbox-field'
import { Panel } from '@/components/common/panel'
import { Message } from '@/components/common/message'
import { fields, type Mode, type Plan, type PlanItem, type Progress as Job } from './use-music-jobs'

const filters = ['all', 'matched', 'empty', 'failed', 'matching', 'waiting'] as const
type State = typeof filters[number]
interface Row {
  track_id: number
  name: string
  artist: string
  state: State
  source: string
  count: number
  problem?: string
  reason?: string
  decision?: 'auto' | 'manual' | 'keep'
  selected?: string
}
interface Page {
  progress: Job
  revision: number
  counts: Record<State, number>
  rows: Row[]
  chosen: number
  auto: boolean
  automatic: number
  state: State
  offset: number
}
interface Props {
  progress: Job
  ids: Set<number>
  mode: Mode
  backup: boolean
  busy: boolean
  refresh: () => Promise<unknown>
  cancel: () => void
  renderReview: (plan: Plan) => ReactNode
}
const action = 'min-h-11 h-auto max-w-full whitespace-normal gap-2 sm:min-h-9'
const muted = 'text-xs text-neutral-500 dark:text-neutral-400'
const green = 'text-emerald-700 dark:text-emerald-400'
const colors = { all: '', matched: green, empty: 'text-amber-700 dark:text-amber-300', failed: 'text-red-600 dark:text-red-400', matching: 'text-blue-600 dark:text-blue-400', waiting: muted }
const size = 24
const wide = '(min-width: 1024px)'
function watch(resize: () => void) {
  const query = matchMedia(wide)
  query.addEventListener('change', resize)
  return () => query.removeEventListener('change', resize)
}
function sameJob(a: Job, b: Job) {
  return a.live && a.online && a.id === b.id && a.target_id === b.target_id && a.scan_id === b.scan_id &&
    a.plan_id === b.plan_id && a.total === b.total && ['running', 'succeeded'].includes(a.status)
}
type Edit = { path: 'draft' | 'retry' | 'review'; track_id?: number; key?: string; auto?: boolean }

export function MusicMatches({ progress, ids, mode, backup, busy, refresh, cancel, renderReview }: Props) {
  const { t } = useTranslation()
  const desktop = useSyncExternalStore(watch, () => matchMedia(wide).matches)
  const [filter, setFilter] = useState<State>('all')
  const [offset, setOffset] = useState(0)
  const [focus, setFocus] = useState<number | null>()
  const [review, setReview] = useState<{ plan: Plan; revision: number }>()
  const base = '/api/music/preview-jobs/' + encodeURIComponent(progress.id)
  const scope = '?plan_id=' + encodeURIComponent(progress.plan_id!)
  const identity = [base, progress.target_id, progress.scan_id, progress.plan_id]
  const page = useQuery<Page>({
    queryKey: [...identity, filter, offset],
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const p = await apiRequest<Page>(base + '/tracks' + scope + '&state=' + filter + '&offset=' + offset + '&limit=' + size, { signal })
      if (!sameJob(p.progress, progress) || (p.progress.version ?? 0) < (progress.version ?? 0) || p.state !== filter ||
        p.offset !== offset || p.counts.all !== ids.size || !p.rows.every(row => ids.has(row.track_id) && (filter === 'all' || row.state === filter)))
        throw new Error(t('music.mismatch'))
      return p
    },
  })
  const data = page.data
  // Don't cancel an in-flight page on every progress tick. If newer
  // results arrived during the request, fetch the latest page afterwards.
  const stale = !!data && (data.progress.version ?? 0) < (progress.version ?? 0)
  const { refetch, isFetching, isError } = page
  useEffect(() => {
    if (stale && !isFetching && !isError) void refetch({ cancelRefetch: false })
  }, [stale, isFetching, isError, refetch])
  const total = data?.counts[filter] ?? 0
  useEffect(() => {
    if (data && offset && offset >= total) setOffset(Math.max(0, offset - size))
  }, [data, total, offset])
  const active = focus === null && !desktop ? undefined : data?.rows.find(row => row.track_id === focus) ?? data?.rows[0]
  const edit = useMutation({
    mutationFn: async ({ path, ...values }: Edit) => {
      const body = { target_id: progress.target_id, scan_id: progress.scan_id, plan_id: progress.plan_id, revision: data!.revision, ...values }
      const route = base + '/' + path
      if (path === 'review') {
        const plan = await apiRequest<Plan>(route, { method: 'POST', body })
        const unseen = new Set(ids)
        if (plan.job_id !== progress.id || plan.base_plan_id !== progress.plan_id || plan.revision !== body.revision ||
          !plan.id || plan.id === progress.plan_id || plan.target_id !== progress.target_id || plan.scan_id !== progress.scan_id ||
          plan.mode !== mode || plan.backup !== backup || !plan.items?.length || plan.items.length !== data!.chosen ||
          !plan.items.every(item => item.track_id && unseen.delete(item.track_id) && item.selected &&
            item.candidates?.some(c => c.key === item.selected) && item.before && item.tags &&
            !data!.rows.some(row => row.track_id === item.track_id && row.selected !== item.selected)))
          throw new Error(t('music.mismatch'))
        setReview({ plan, revision: body.revision })
      } else {
        const updated = await apiRequest<Job>(route, { method: 'POST', body })
        if (!sameJob(updated, progress)) throw new Error(t('music.mismatch'))
      }
    },
    onSettled: async () => { await refresh() },
  })
  if (page.error) return <Message variant="error">
    {page.error.message} <Button className={action} onClick={() => void page.refetch()}>{t('music.retry')}</Button>
    <Button variant="outline" className={action} disabled={busy} onClick={cancel}>{t('music.cancel')}</Button>
  </Message>
  if (!data) return <Panel title={t('music.online')}>{t('common.loading')}</Panel>
  const { counts, rows } = data
  const locked = !!review && !stale && review.revision === data.revision && data.progress.status === 'succeeded'
  const disabled = busy || locked || edit.isPending || (stale && progress.status === 'succeeded')
  const done = counts.all - counts.waiting - counts.matching
  const source = (names: string) => names.split(',').filter(Boolean).map(name => t('music.' + name, { defaultValue: name })).join(' → ')
  function move(next: number, state = filter) {
    setFocus(undefined)
    setFilter(state)
    setOffset(next)
  }
  const details = active && <Details key={active.track_id} row={active} base={base} scope={scope} job={progress} disabled={disabled} edit={edit.mutate} source={source} />
  return <Panel title={t('music.online')} description={t('music.' + mode) + ' · ' + t('music.job_' + data.progress.status)}>
    <div className="min-w-0 space-y-4 tabular-nums">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p role="status"><strong className="text-lg">{done} / {counts.all}</strong> · {t('music.processed')}</p>
        <div className="flex flex-wrap gap-2">
          {counts.failed > 0 && <Button className={action} variant="outline" disabled={disabled} onClick={() => edit.mutate({ path: 'retry' })}><Refresh size={15} />{t('music.retryFailed')}</Button>}
          <Button className={action} variant="outline" disabled={disabled} onClick={cancel}>{t(progress.status === 'running' ? 'music.cancel' : 'music.discard')}</Button>
        </div>
      </div>
      {!!data.progress.skipped && <Message variant="warning">{t('music.state_unattempted')}</Message>}
      <Progress value={done} max={counts.all} aria-label={t('music.processed')} />
      <nav className="flex flex-wrap gap-2" aria-label={t('music.filter')}>
        {filters.map(key => <Button key={key} variant={filter === key ? 'primary' : 'outline'} className={action + ' px-2 text-xs'}
          aria-label={t('music.filter_' + key) + ' ' + counts[key]} aria-pressed={filter === key} disabled={edit.isPending} onClick={() => move(0, key)}>
          <span className={filter === key ? '' : colors[key]}>{t('music.filter_' + key)}</span><b>{counts[key]}</b>
        </Button>)}
      </nav>
      <CheckboxField checked={data.auto} disabled={disabled} label={t('music.auto')} description={t('music.threshold')}
        onCheckedChange={auto => edit.mutate({ path: 'draft', auto })} />
      <div className="grid min-w-0 items-start gap-4 lg:grid-cols-[minmax(0,36%)_minmax(0,1fr)]">
        <div className="min-w-0">
          <div className="space-y-1 lg:max-h-[42rem] lg:overflow-y-auto lg:pr-1">
            {!rows.length && <p className={muted}>{t('music.noRows')}</p>}
            {rows.map(row => {
              const expanded = row === active
              return <div key={row.track_id} className="min-w-0">
                <button type="button" aria-expanded={expanded} onClick={() => setFocus(expanded && !desktop ? null : row.track_id)}
                  className={'grid w-full cursor-pointer grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 rounded-xl border p-2.5 text-left hover:bg-neutral-100 dark:hover:bg-neutral-800 ' +
                    (expanded ? 'border-emerald-500 bg-emerald-50 dark:bg-emerald-950/45' : 'border-transparent border-b-neutral-200 dark:border-b-neutral-800')}>
                  <span className="min-w-0"><strong className="block truncate" title={row.name}>{row.name}</strong>
                    <span className={'block truncate ' + muted}>{row.artist || t('music.unknown')}</span></span>
                  <span className={'text-right text-xs font-semibold ' + colors[row.state]}>
                    {t('music.filter_' + row.state)} {row.count > 0 && row.count}
                    {row.decision && <span className="block">{t('music.pick_' + row.decision)}</span>}
                  </span>
                  {row.source && <span className={'col-span-2 ' + muted}>{source(row.source)}</span>}
                  {row.problem && <span className="col-span-2 whitespace-pre-line break-all text-xs text-amber-700 dark:text-amber-300">{row.problem}</span>}
                </button>
                {expanded && !desktop && details}
              </div>
            })}
          </div>
          {total > size && <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
            <Button className={action} variant="outline" aria-label={t('music.prev')} disabled={!offset} onClick={() => move(offset - size)}><ChevronLeft size={16} /></Button>
            {offset + 1}–{offset + rows.length} / {total}
            <Button className={action} variant="outline" aria-label={t('music.next')} disabled={offset + size >= total} onClick={() => move(offset + size)}><ChevronRight size={16} /></Button>
          </div>}
        </div>
        {desktop && details}
      </div>
      {edit.error && <Message variant="error">{edit.error.message}</Message>}
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-neutral-200 pt-4 dark:border-neutral-800">
        <p>{t('music.draft', { count: data.chosen, auto: data.automatic })}<span className={'mt-1 block ' + muted}>{t(data.progress.status === 'running' ? 'music.finishFirst' : 'music.subset')}</span></p>
        <Button className={action} disabled={busy || stale || edit.isPending || !data.chosen || data.progress.status !== 'succeeded'}
          onClick={() => locked ? setReview(undefined) : edit.mutate({ path: 'review' })}>{t(locked ? 'music.unlock' : 'music.summary')}</Button>
      </div>
      {locked && !page.error && !edit.isPending && renderReview(review!.plan)}
    </div>
  </Panel>
}

function Details({ row, job, base, scope, disabled, edit, source }: {
  row: Row; job: Job; base: string; scope: string; disabled: boolean; edit: (edit: Edit) => void; source: (value: string) => string
}) {
  const { t } = useTranslation()
  const [option, setOption] = useState<string>()
  const [only, setOnly] = useState(false)
  const detail = useQuery({
    queryKey: [base, scope, row.track_id, row.state],
    retry: false, staleTime: Infinity, gcTime: 60000,
    queryFn: async ({ signal }) => {
      const value = await apiRequest<{ progress: Job; item: PlanItem; row: Row }>(base + '/tracks/' + row.track_id + scope, { signal })
      if (!sameJob(value.progress, job) || value.item.track_id !== row.track_id || value.row.track_id !== row.track_id ||
        !value.item.tags || (row.state === 'matched' && (value.item.candidates?.length !== row.count || !value.item.candidates.every(c => c.key))))
        throw new Error(t('music.mismatch'))
      return value.item
    },
  })
  if (detail.error) return <Message variant="error">{detail.error.message} <Button className={action} onClick={() => void detail.refetch()}>{t('music.retry')}</Button></Message>
  if (!detail.data) return <p>{t('common.loading')}</p>
  const item = detail.data
  const tags = item.tags!
  const options = row.state === 'matched' ? item.candidates ?? [] : []
  const candidate = options.find(c => c.key === (option ?? row.selected)) ?? options[0]
  const changed = fields.filter(field => candidate?.[field] && candidate[field] !== tags[field])
  const duration = (seconds?: number) => seconds ? (Math.floor(seconds / 60) + ':' + String(Math.floor(seconds % 60)).padStart(2, '0')) : '—'
  const stats = [
    [t('music.format'), tags.Codec], [t('music.duration'), duration(tags.Duration)], [t('music.bitrate'), tags.Bitrate && Math.round(tags.Bitrate / 1000) + ' kb/s'],
    [t('music.rate'), tags.SampleRate && tags.SampleRate + ' Hz'], [t('music.depth'), tags.BitDepth && tags.BitDepth + ' bit'],
  ]
  return <article className="my-1 min-w-0 space-y-3 rounded-xl border border-neutral-200 p-3 dark:border-neutral-800 sm:p-4">
    <div className="flex items-center gap-3">
      <div className="relative grid size-14 shrink-0 place-items-center overflow-hidden rounded-lg bg-neutral-100 text-neutral-400 dark:bg-neutral-800">
        <Disc size={32} />
        {candidate?.ArtworkURL && <img key={candidate.ArtworkURL} src={candidate.ArtworkURL} alt={t('music.cover')} referrerPolicy="no-referrer"
          className="absolute inset-0 size-full object-cover" onError={e => { e.currentTarget.hidden = true }} />}
      </div>
      <div className="min-w-0"><h3 className="font-semibold">{tags.Title || row.name}</h3>
        <p className={muted}>{tags.Artist || t('music.unknown')} · {tags.Album || '—'}</p></div>
    </div>
    <p className={'break-all font-mono ' + muted}>{item.source}</p>
    <dl className="flex flex-wrap gap-x-4 gap-y-2 rounded-lg bg-neutral-50 p-2 dark:bg-neutral-800">
      {stats.map(([name, value]) => <div key={name}><dt className={muted}>{name}</dt><dd className="text-xs font-medium">{value || '—'}</dd></div>)}
    </dl>
    {item.warnings?.map(warning => <Message key={warning} variant="warning">{warning}</Message>)}
    {!candidate ? <>
      <p>{item.match === 'unattempted' ? t('music.state_unattempted') : t('music.filter_' + row.state)}</p>
      {row.state === 'failed' && <Button className={action} variant="outline" disabled={disabled} onClick={() => edit({ path: 'retry', track_id: row.track_id })}>{t('music.retryOne')}</Button>}
    </> : <>
      <AppSelect ariaLabel={t('music.version')} className="min-h-11 min-w-0 [&>span]:truncate" value={candidate.key!}
        onValueChange={setOption} options={options.map((c, index) => ({ value: c.key!, label: [index + 1 + '. ' + c.Title, c.Artist, c.Album, c.Year, c.Version].filter(Boolean).join(' · ') }))} />
      <div className="space-y-1 text-xs">
        <p className="font-semibold">{source(candidate.Provider)} · {candidate.Version || candidate.Album || candidate.Title} · {duration(candidate.Duration)} {candidate.ID && '#' + candidate.ID}</p>
        <p>{t('music.confidence')} {Math.round(candidate.Confidence * 100)}% · {candidate.Explanation?.split(',').map(v => t('music.' + v + 'Field')).join(' / ')}</p>
        <p className={row.reason === 'eligible' ? green : muted}>{t('music.why_' + row.reason)}</p>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>{t('music.diff', { count: changed.length })}</strong>
        <CheckboxField label={t('music.only')} checked={only} onCheckedChange={setOnly} />
      </div>
      <dl className="text-xs sm:text-sm">
        <div aria-hidden className="grid grid-cols-2 gap-2 rounded-md bg-neutral-100 p-2 font-semibold dark:bg-neutral-800 sm:grid-cols-[22%_1fr_1fr]">
          <span className="hidden sm:block">{t('music.field')}</span><span>{t('music.original')}</span><span>{t('music.proposed')}</span>
        </div>
        {(only ? changed : fields).map(field => <div key={field} className="grid grid-cols-2 items-start gap-2 border-b border-neutral-200 p-2 dark:border-neutral-800 sm:grid-cols-[22%_1fr_1fr]">
          <dt className="col-span-2 font-medium sm:col-span-1">{t('music.' + field.toLowerCase() + 'Field')}</dt>
          <dd className={tags[field] ? '' : muted}>{tags[field] || t('music.missing')}</dd>
          <dd className={changed.includes(field) ? green + ' rounded bg-emerald-50 font-semibold dark:bg-emerald-950' : candidate[field] ? '' : muted}>
            {candidate[field] || t('music.preserve')}
          </dd>
        </div>)}
      </dl>
      <div className="flex flex-wrap gap-2">
        <Button className={action} disabled={disabled || !candidate.key || (row.decision === 'manual' && candidate.key === row.selected)}
          onClick={() => edit({ path: 'draft', track_id: row.track_id, key: candidate.key })}>{t('music.adopt')}</Button>
        <Button className={action} variant="outline" disabled={disabled || row.decision === 'keep'}
          onClick={() => edit({ path: 'draft', track_id: row.track_id, key: '' })}>{t('music.keep')}</Button>
      </div>
      {row.decision && <p className={muted}>{t('music.pick_' + row.decision)} {row.selected && '#' + (options.findIndex(c => c.key === row.selected) + 1)} · {t('music.pending')}</p>}
    </>}
  </article>
}
