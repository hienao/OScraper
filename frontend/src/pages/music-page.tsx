import { useEffect, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, Refresh, Settings, Check } from '@appica/icons-react'
import { Button } from '@appica/ui-react/button'
import { Badge } from '@appica/ui-react/badge'
import { Input } from '@appica/ui-react/input'
import { apiRequest } from '@/api/client'
import type { ScrapeTarget } from '@/api/types'
import { Panel } from '@/components/common/panel'
import { AppSelect } from '@/components/common/app-select'
import { CheckboxField } from '@/components/common/checkbox-field'
import { FormField } from '@/components/common/form-field'
import { Message } from '@/components/common/message'
import { useMusicScan } from './use-music-scan'

import { Progress } from '@appica/ui-react/progress'
import { MusicMatches } from './music-matches'
import { fields, useMusicJobs, type Mode, type Plan, type PlanItem } from './use-music-jobs'

const muted = 'text-sm text-neutral-500 dark:text-neutral-400'
const control = 'min-h-11 gap-2 sm:min-h-9'
const confidence = (value: number) => Math.round(value * 100) + '%'

export function MusicPage() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const raw = params.get('target_id')
  const invalid = raw !== null && (!/^[1-9]\d*$/.test(raw) || !Number.isSafeInteger(Number(raw)))
  return <div className="mx-auto min-w-0 max-w-7xl space-y-5 px-4 py-6 text-sm sm:px-6 lg:px-8 [overflow-wrap:anywhere]">
    <Link to="/targets" className="inline-flex min-h-11 items-center gap-2 font-medium text-emerald-700 dark:text-emerald-400">
      <ArrowLeft size={16} />{t('music.back')}
    </Link>
    {invalid ? <Message variant="error">{t('music.invalid')}</Message> : <MusicProcessor key={raw ?? 'legacy'} id={Number(raw)} />}
  </div>
}

function MusicProcessor({ id }: { id: number }) {
  const { t, i18n } = useTranslation()
  const [root, setRoot] = useState<string>()
  const [customPath, setPath] = useState<string>()
  const [limit, setLimit] = useState(50)
  const [reviewLimit, setReviewLimit] = useState(50)
  const target = useQuery({
    queryKey: ['music-target', id], enabled: !!id,
    queryFn: () => apiRequest<ScrapeTarget>(`/api/scrape-targets/${id}`),
  })
  const local = target.data?.id === id && target.data.source_type === 'local' && target.data.enabled && target.data.library_type === 'music'
  const rename = !id || target.data?.rename_enabled

  const roots = useQuery({
    queryKey: ['music-roots', id], enabled: !id || local,
    queryFn: () => apiRequest<{ roots: string[] }>(id ? `/api/music/roots?target_id=${id}` : '/api/music/roots'),
  })
  const options = roots.data?.roots ?? []
  const directory = root ?? options[0] ?? ''
  const path = customPath ?? directory
  const { latest, start } = useMusicScan(id, local)
  const scan = latest.data
  const tracks = scan?.tracks ?? []
  const scanning = start.isPending || scan?.status === 'running'
  const ready = !id || (!start.isError && scan?.status === 'succeeded' && tracks.length > 0 && !scanning)
  const jobs = useMusicJobs(id, scan, !!rename)
  const { mode, backup, selected, progress, running } = jobs
  const preview = useMutation({
    mutationFn: async () => {
      const body = { paths: [path], mode, backup }
      const result = await apiRequest<Plan>('/api/music/preview', { method: 'POST', body })
      if ((result.target_id ?? 0) !== id) throw new Error(t('music.mismatch'))
      if (!result.id || result.mode !== mode || result.backup !== backup) throw new Error(t('errors.invalidResponse'))
      return { result, path, scanId: scan?.id }
    },
  })
  const execute = useMutation({
    mutationFn: async (plan: Plan) => {
      const result = await apiRequest<{ executed: boolean; plan_id: string }>('/api/music/execute', {
        method: 'POST', body: { target_id: id || undefined, plan_id: plan.id, confirm: true },
      })
      if (!result.executed || result.plan_id !== plan.id) throw new Error(t('errors.invalidResponse'))
      return plan.items?.length ?? 0
    },
    onSettled: () => { preview.reset(); jobs.clear() },
  })
  const current = preview.data
  const plan = id ? jobs.plan : current && current.path === path && current.scanId === scan?.id && current.result.mode === mode ? current.result : undefined
  const items = plan?.items ?? []
  const matches = new Map(jobs.matches?.map(item => [item.track_id, item]))
  const blocked = plan && isBlocked(plan)
  const busy = preview.isPending || execute.isPending || jobs.pending
  function reset() { preview.reset(); execute.reset(); jobs.clear(); setReviewLimit(50) }
  const feedback = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (execute.isSuccess || execute.error || preview.error || start.error) feedback.current?.focus()
  }, [execute.isSuccess, execute.error, preview.error, start.error])
  const failed = [target, roots, latest].find(query => query.error)
  if (failed) return <Panel title={t('music.title')}>
    <Message variant="error">{failed.error?.message}</Message>
    <Button className={control + ' mt-3'} disabled={failed.isFetching} onClick={() => void failed.refetch()}>{t('music.retry')}</Button>
  </Panel>
  if (id && target.data && !local) return <Message variant="warning">{target.data.source_type === 'openlist' ? t('music.remote') : t('music.unavailable')}</Message>
  if (roots.isPending || (id && latest.isPending)) return <Panel title={t('music.title')}>{t('common.loading')}</Panel>
  if (id && (directory !== target.data?.root_path || (scan && scan.target_id !== id))) return <Message variant="error">{t('music.unavailable')}</Message>
  const error = start.error || preview.error || execute.error || jobs.error
  return <>
    <Panel title={t('music.title')} action={id ? <Button className={control} variant={ready && !execute.isSuccess ? 'outline' : 'primary'}
      disabled={busy || scanning} onClick={() => { reset(); start.mutate() }}>
      <Refresh size={16} />{scanning ? t('music.running') : scan ? t('music.rescan') : t('music.scan')}
    </Button> : undefined}>
      {id ? <div className="space-y-3">
        <h3 className="text-lg font-semibold">{target.data?.name} <span className={muted}>#{id}</span></h3>
        <p className="break-all rounded-lg bg-neutral-100 px-3 py-2 font-mono dark:bg-neutral-800">{directory}</p>
        <div className="flex flex-wrap items-center gap-2">
          {t('music.latest')}
          <Badge variant="outline">{scanning ? t('music.running') : scan ? t('music.' + scan.status, { defaultValue: scan.status }) : t('music.none')}</Badge>
          {!scanning && scan && t('music.count', { count: tracks.length })}
          {scan?.created_at && !start.isPending && <span className={muted}>{new Date(scan.created_at).toLocaleString(i18n.language)}</span>}
        </div>
        {!start.error && !scanning && !ready && <p className={muted}>{scan?.error || t(scan?.status === 'failed' ? 'music.failed' : scan ? 'music.empty' : 'music.start')}</p>}
      </div> : <div className="grid min-w-0 gap-3 sm:grid-cols-2">
        <h3 className="font-semibold sm:col-span-2">{t('music.legacy')}</h3>
        <FormField label={t('music.root')}><AppSelect disabled={busy} className={control} ariaLabel={t('music.root')} value={directory}
          options={options.map(value => ({ value, label: value }))} onValueChange={value => { reset(); setRoot(value); setPath(undefined) }} /></FormField>
        <FormField label={t('music.path')}><Input className={control} disabled={busy} value={path} onChange={e => { reset(); setPath(e.target.value) }} /></FormField>
      </div>}
    </Panel>
    {(error || execute.isSuccess) && <div ref={feedback} tabIndex={-1} className="scroll-mt-24">
      {error && <Message variant="error">{error.message} {execute.error && t('music.partial')}</Message>}
      {jobs.canRefresh && <Button className={control} variant="outline" onClick={() => void jobs.refresh()}>{t('music.retry')}</Button>}
      {execute.isSuccess && <Message variant="success"><strong>{t('music.done')}</strong> · {t('music.result', { count: execute.data })} {id ? t('music.refresh') : ''}</Message>}
    </div>}
    {ready && !(id && execute.isSuccess) && <Panel title={t('music.settings')} icon={<Settings size={19} />} description={t(id ? 'music.scope' : 'music.legacyScope')}>
      <div className="grid min-w-0 gap-4 lg:grid-cols-2">
        <FormField label={t('music.mode')}>
          <AppSelect disabled={busy} className={control} ariaLabel={t('music.mode')} value={mode}
            options={['rename', 'tags', 'tags_and_rename'].map(value => ({ value, label: t('music.' + value), disabled: !rename && value !== 'tags' }))}
            onValueChange={value => { reset(); jobs.setMode(value as Mode) }} />
        </FormField>
        <CheckboxField disabled={busy} label={t('music.backup')} description={t('music.backupHint')} checked={backup}
          onCheckedChange={value => { reset(); jobs.setBackup(value) }} />
      </div>
      <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
        <p className={muted}>{!rename && t('music.locked')} {t('music.formats')}</p>
        {id > 0 && <p className="font-semibold">{t('music.selected', { selected: selected.size, total: tracks.length })}</p>}
        <Button className={control} variant={plan && items.length && !blocked ? 'outline' : 'primary'}
          disabled={busy || running || !path.trim() || (!!id && !selected.size)}
          onClick={() => { execute.reset(); setReviewLimit(50); if (id) jobs.submit(); else preview.mutate() }}>
          {preview.isPending || jobs.pending ? t('music.preparing') : progress && !progress.online && !running && progress.status !== 'succeeded' ? t('music.retry') : t('music.preview')}
        </Button>
      </div>
      {progress && !(jobs.live && ['running', 'succeeded'].includes(progress.status)) && <div className="mt-4 space-y-2" role="status">
        <p>{t(progress.online ? 'music.online' : 'music.preview')} · {t('music.job_' + progress.status)} · {t('music.progress', { ...progress })} {progress.skipped ? t('music.skipped', { count: progress.skipped }) : ''}</p>
        <Progress aria-label={t('music.preview')} max={progress.total} value={progress.succeeded + progress.failed + (progress.skipped ?? 0)} />
        {progress.error && <Message variant="warning">{progress.reason === 'format' ? t('music.formats') : progress.status === 'failed' ? t('music.scanHint') : progress.error + ' ' + t('music.onlineHint')}</Message>}
        {jobs.live && progress.status === 'cancelled' && <Button className={control} onClick={jobs.resume}>{t('music.backLocal')}</Button>}
        {running && <Button className={control} variant="outline" disabled={busy} onClick={jobs.cancel}>{t('music.cancel')}</Button>}
      </div>}
    </Panel>}
    {jobs.live && ready && progress && !jobs.error && ['running', 'succeeded'].includes(progress.status) &&
      <MusicMatches key={progress.id} progress={progress} ids={selected} mode={mode} backup={backup} busy={busy}
        cancel={jobs.cancel} refresh={jobs.refresh} renderReview={review => <Review plan={review} disabled={busy} executing={execute.isPending} execute={execute.mutate} />} />}
    {plan && ready && <Panel title={t('music.review')} description={t('music.reference')} icon={<Check size={19} />}>
      <div className="space-y-4">
        <p className="font-semibold">{t('music.' + mode)} · {t('music.all', { count: items.length })}</p>
        {id > 0 && <div className="space-y-2">
          <p className={muted}>{t('music.disclosure')}</p>
          <Button className={control} variant="outline" disabled={busy || running} onClick={() => jobs.submit(plan.id)}>
            {progress?.online ? t('music.retryOnline') : t('music.online')}
          </Button>
          {progress?.online && progress.failed > 0 && progress.status === 'succeeded' &&
            <Button className={control + ' ms-2'} disabled={busy || running} onClick={() => jobs.submit(plan.id, true)}>{t('music.retryFailed')}</Button>}
        </div>}
        {items.slice(0, reviewLimit).map(item => <Change key={item.source} item={item} match={matches.get(item.track_id)} mode={mode} disabled={busy || running} choose={jobs.choose} />)}
        {items.length > reviewLimit && <Button className={control} variant="outline" onClick={() => setReviewLimit(reviewLimit + 50)}>{t('music.more')}</Button>}
        <Confirmation plan={plan} disabled={busy} executing={execute.isPending} execute={execute.mutate} />
      </div>
    </Panel>}
    {id > 0 && ready && !jobs.live && !execute.isSuccess && <Panel title={t('music.tracks')} description={t('music.count', { count: tracks.length })}>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <Button className={control} variant="outline" disabled={busy} onClick={() => { reset(); jobs.select(tracks.map(track => track.id)) }}>{t('music.selectAll')}</Button>
        <Button className={control} variant="outline" disabled={busy} onClick={() => { reset(); jobs.select([]) }}>{t('music.clear')}</Button>
        {t('music.selected', { selected: selected.size, total: tracks.length })}
      </div>
      <ol className="grid gap-3 xl:grid-cols-2">
        {tracks.slice(0, limit).map(track => <li key={track.id} className="min-w-0 space-y-2 rounded-xl border border-neutral-200 p-4 dark:border-neutral-800">
          <CheckboxField disabled={busy} checked={selected.has(track.id)}
            label={`${track.title || track.path?.split('/').pop()} · ${track.artist || t('music.unknown')}`}
            onCheckedChange={checked => {
              reset()
              const next = new Set(selected)
              if (checked) next.add(track.id)
              else next.delete(track.id)
              jobs.select([...next])
            }} />
          <p>{[track.album, track.codec, track.provider || t('music.local'), track.provider && track.Confidence != null && confidence(track.Confidence)].filter(Boolean).join(' · ')}</p>
          <p className={muted + ' break-all'}>{track.path}</p>
        </li>)}
      </ol>
      {tracks.length > limit && <Button className={control + ' mt-3'} variant="outline" onClick={() => setLimit(limit + 50)}>{t('music.more')}</Button>}
    </Panel>}
  </>
}

function isBlocked(plan: Plan) {
  const items = plan.items ?? []
  return plan.read_only || items.some(item => !item.target || item.warnings?.some(w => w.includes('CUE'))) ||
    (plan.mode !== 'tags' && new Set(items.map(item => item.target)).size !== items.length)
}

interface ReviewProps { plan: Plan; disabled: boolean; executing: boolean; execute: (plan: Plan) => void }

function Review(props: ReviewProps) {
  const { t } = useTranslation()
  const [limit, setLimit] = useState(30)
  const items = props.plan.items ?? []
  return <section className="space-y-3">
    <h3 className="font-semibold">{t('music.review')}</h3>
    {items.slice(0, limit).map(item => <Change key={item.source} item={item} mode={props.plan.mode} disabled />)}
    {limit < items.length && <Button className={control} variant="outline" onClick={() => setLimit(limit + 30)}>{t('music.more')}</Button>}
    <Confirmation {...props} />
  </section>
}

function Confirmation({ plan, disabled, executing, execute }: ReviewProps) {
  const { t, i18n } = useTranslation()
  const mode = plan.mode
  const items = plan.items ?? []
  const blocked = isBlocked(plan)
  return !items.length || blocked ? <Message variant="warning">{t(items.length ? 'music.blocked' : 'music.noItems')}</Message> :
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div>
        <p className="font-semibold">{t('music.all', { count: items.length })} · {t('music.' + mode)}</p>
        <p className={muted}>{t(plan.backup ? 'music.backed' : 'music.noBackup')}</p>
        {plan.expires_at && <p className={muted}>{t('targets.previewExpires', { value: new Date(plan.expires_at).toLocaleString(i18n.language) })}</p>}
      </div>
      <Button className={control} disabled={disabled} onClick={() => execute(plan)}>{executing ? t('music.executing') : t('music.confirm')}</Button>
    </div>
}

function Change({ item, match, mode, disabled, choose }: { disabled: boolean; choose?: (track: number, key: string) => void; item: PlanItem; match?: PlanItem; mode: Mode }) {
  const { t } = useTranslation()
  const tags = item.tags
  const candidates = match?.candidates ?? item.candidates
  return <article className="min-w-0 [overflow-wrap:anywhere] space-y-3 rounded-xl border border-neutral-200 p-4 dark:border-neutral-800">
    <dl className="grid gap-3 md:grid-cols-2">
      <div><dt className={muted}>{t('music.before')}</dt><dd className="break-all">{item.source}</dd></div>
      <div><dt className={muted}>{t('music.after')}</dt><dd className="break-all font-medium text-emerald-700 dark:text-emerald-400">
        {mode === 'tags' || item.source === item.target ? t('music.unchanged') : item.target || '—'}
      </dd></div>
    </dl>
    {mode !== 'rename' && tags && <p>{t('music.rewrite')} · {[tags.Title, tags.Artist, tags.Album, tags.TrackNumber, tags.Year, tags.Genre].filter(Boolean).join(' · ')}</p>}
    {item.selected && <p className="font-semibold">{t('music.chosen')} · {item.candidates?.find(c => c.key === item.selected)?.Provider}</p>}
    {item.before && tags && fields.map(field => item.before![field] !== tags[field] &&
      <p key={field}>{t('music.' + field.toLowerCase() + 'Field')} · {item.before![field] || '—'} → <strong>{tags[field] || '—'}</strong></p>)}
    {(match?.match || item.match) && <p className={muted}>{t('music.state_' + (match?.match || item.match))}</p>}
    {choose && candidates?.map((c, index) => <div key={c.key ?? index} className="flex min-w-0 flex-wrap items-center justify-between gap-2">
      {c.ArtworkURL && <img key={c.ArtworkURL} src={c.ArtworkURL} alt="" width={56} height={56} className="rounded-md object-cover"
        loading="lazy" decoding="async" referrerPolicy="no-referrer" onError={event => { event.currentTarget.hidden = true }} />}
      <p className={muted + ' min-w-0 flex-1 basis-44'}>{c.Provider} · {c.Title} · {c.Artist} {c.Album}{!!c.Year && ' · ' + c.Year} · {t('music.confidence')} {confidence(c.Confidence)}
        {c.Explanation && ' · ' + c.Explanation.split(',').map(field => t('music.' + field + 'Field')).join(' / ')}</p>
      {match && c.key && item.track_id && <Button className={control} variant="outline" disabled={disabled || item.selected === c.key}
        onClick={() => choose(item.track_id!, c.key!)}>{t(item.selected === c.key ? 'music.chosen' : 'music.use')}</Button>}
    </div>)}
    {choose && item.selected && <Button className={control} disabled={disabled || !match} variant="outline" onClick={() => choose(item.track_id!, '')}>{t('music.restore')}</Button>}
    {match && !match.match && !candidates?.length && <p className={muted}>{t('music.noMatch')}</p>}
    {(match?.warnings ?? item.warnings)?.map(w => <Message key={w} variant="warning">{w}</Message>)}
  </article>
}
