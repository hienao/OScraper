import { useMemo, useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import type { MusicScan } from '@/api/services'
import { apiRequest } from '@/api/client'

export type Mode = 'rename' | 'tags' | 'tags_and_rename'
export const fields = ['Title', 'Artist', 'Album', 'AlbumArtist', 'Year', 'Genre', 'TrackNumber', 'DiscNumber'] as const
interface Tags {
  Title: string; Artist: string; Album: string; AlbumArtist?: string; TrackNumber: number; DiscNumber?: number; Year: number; Genre: string
  Codec?: string; Duration?: number; Bitrate?: number; SampleRate?: number; BitDepth?: number
}
export interface PlanItem {
  track_id?: number
  source: string
  target: string
  warnings?: string[]
  tags?: Tags
  match?: string
  selected?: string
  before?: PlanItem['tags']
  candidates?: (Partial<Tags> & { key?: string; Version?: string; ID?: string; ArtworkURL?: string; Explanation?: string; Provider: string; Title: string; Artist: string; Album: string; Confidence: number })[]
}
export interface Plan {
  job_id?: string
  base_plan_id?: string
  revision?: number
  id: string
  scan_id?: string
  target_id?: number
  read_only: boolean
  mode: Mode
  backup: boolean
  items: PlanItem[] | null
  expires_at?: string
}

export interface Progress {
  live?: boolean
  version?: number
  id: string
  target_id: number
  scan_id: string
  plan_id?: string
  online: boolean
  total: number
  succeeded: number
  failed: number
  skipped?: number
  reason?: string
  error?: string
  status: 'running' | 'failed' | 'cancelled' | 'succeeded'
}
interface Session {
  target: number
  scan: string
  mode: Mode
  backup: boolean
  ids: number[]
  local: string
  online?: string
  livePlan?: string
}

const url = '/api/music/preview-jobs'
const key = 'music-preview-job'
function restore(): Session | undefined {
  try {
    const value = JSON.parse(sessionStorage.getItem(key) || 'null')
    if (value?.local && Array.isArray(value.ids) && (!value.livePlan || value.online)) return value
  } catch { /* Storage may be disabled. */ }
}
function save(value?: Session) {
  try {
    if (value) sessionStorage.setItem(key, JSON.stringify(value))
    else sessionStorage.removeItem(key)
  } catch { /* An oversized selection can still run in this tab. */ }
}
const stop = (id: string) => apiRequest(`${url}/${encodeURIComponent(id)}/cancel`, { method: 'POST' })

function useResult(session: Session | undefined, online: boolean, planId?: string) {
  const { t } = useTranslation()
  const job = online ? session?.online : session?.local
  return useQuery<{ progress: Progress; plan?: Plan }>({
    queryKey: ['music-preview', session?.target, session?.scan, job, online],
    enabled: !!job && (online ? !!planId : !session?.livePlan),
    refetchOnWindowFocus: online,
    retry: false,
    gcTime: 0,
    refetchInterval: q => !q.state.error && q.state.data?.progress.status === 'running' ? 750 : false,
    queryFn: async ({ signal }) => {
      const path = url + '/' + encodeURIComponent(job!)
      const progress = await apiRequest<Progress>(path, { signal })
      if (!session || progress.id !== job || progress.target_id !== session.target || progress.scan_id !== session.scan ||
        progress.online !== online || progress.total !== session.ids.length) throw new Error(t('music.mismatch'))
      if (online && session.livePlan) {
        if (!progress.live || (progress.status !== 'cancelled' && progress.plan_id !== planId)) throw new Error(t('music.mismatch'))
        return { progress }
      }
      if (progress.status !== 'succeeded') return { progress }
      const plan = await apiRequest<Plan>(path + '/result', { signal })
      const ids = new Set(session.ids)
      if (!plan.id || plan.id !== progress.plan_id || (online && plan.id !== planId) || plan.target_id !== session.target ||
        plan.scan_id !== session.scan || plan.mode !== session.mode || plan.backup !== session.backup ||
        plan.items?.length !== ids.size || !plan.items.every(item => item.track_id && ids.delete(item.track_id))) throw new Error(t('music.mismatch'))
      return { progress, plan }
    },
  })
}

export function useMusicJobs(target: number, scan: MusicScan | null | undefined, rename: boolean) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [saved, setSaved] = useState(restore)
  const session = saved && saved.target === target && saved.scan === scan?.id ? saved : undefined
  const [selection, setSelection] = useState<{ scan?: string; ids: number[] }>()
  const selected = useMemo(() => new Set(
    selection && selection.scan === scan?.id ? selection.ids : session?.ids ?? scan?.tracks?.map(track => track.id),
  ), [selection, session, scan])
  const [choice, setMode] = useState<Mode>(saved?.target === target ? saved.mode : 'rename')
  const [backup, setBackup] = useState(saved?.target === target ? saved.backup : true)
  const mode = rename ? choice : 'tags'
  const active = session?.mode === mode && session.backup === backup ? session : undefined
  const local = useResult(active, false)
  const online = useResult(active, true, active?.livePlan ?? local.data?.plan?.id)
  const mounted = useRef(false)
  const latestScan = useRef(scan?.id)
  latestScan.current = scan?.id
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  useEffect(() => {
    if (saved && (saved.target !== target || (scan && saved.scan !== scan.id))) {
      void stop(saved.local).catch(() => {})
      save()
      setSaved(undefined)
    }
  }, [saved, target, scan])

  const cancel = useMutation({ mutationFn: stop })
  const start = useMutation({
    mutationFn: async ({ plan_id, retry_job }: { plan_id?: string; retry_job?: string }) => {
      const ids = [...selected]
      const live = !!plan_id && !retry_job && local.data?.progress.live
      const body = { live: live || undefined, target_id: target, scan_id: scan!.id, track_ids: ids, mode, backup, plan_id, retry_job }
      const job = await apiRequest<Progress>(url, { method: 'POST', body })
      if (!job.id || job.target_id !== target || job.scan_id !== scan!.id || job.total !== ids.length || (live && (!job.live || job.plan_id !== plan_id)) || job.online !== !!plan_id) throw new Error(t('music.mismatch'))
      if (!mounted.current || latestScan.current !== scan!.id) { await stop(job.id); return }
      const next: Session = { livePlan: live ? plan_id : undefined, target, scan: scan!.id, mode, backup, ids, local: plan_id ? active!.local : job.id, online: plan_id ? job.id : undefined }
      save(next)
      setSaved(next)
    },
  })
  const choose = useMutation({
    mutationFn: async ({ track, key }: { track: number; key: string }) => {
      const previous = local.data!.plan!
      const plan = await apiRequest<Plan>(url + '/' + encodeURIComponent(active!.online!) + '/select', {
        method: 'POST', body: { target_id: target, scan_id: active!.scan, plan_id: previous.id, choices: { [track]: key } },
      })
      const ids = new Set(active!.ids)
      if (!plan.id || plan.id === previous.id || plan.target_id !== target || plan.scan_id !== active!.scan ||
          plan.mode !== mode || plan.backup !== backup || plan.items?.length !== ids.size ||
          !plan.items.every(item => item.track_id && ids.delete(item.track_id)) ||
          !plan.items.some(item => item.track_id === track && (item.selected ?? '') === key)) throw new Error(t('music.mismatch'))
      for (const result of [local, online]) {
        const remote = result === online
        const job = remote ? active!.online : active!.local
        const data = result.data!
        client.setQueryData(['music-preview', target, active!.scan, job, remote], {
          progress: { ...data.progress, plan_id: plan.id }, plan: remote ? { ...data.plan, id: plan.id } : plan,
        })
      }
    },
  })
  function clear() {
    choose.reset()
    if (session) {
      setSelection({ scan: session.scan, ids: [...selected] })
      cancel.mutate(session.local)
      setSaved(undefined)
      if (restore()?.local === session.local) save()
    }
    start.reset()
  }
  const current = active?.online ? online : local
  const progress = current.data?.progress
  return {
    selected, mode, backup, setMode, setBackup, clear, progress,
    live: !!active?.livePlan,
    refresh: () => current.refetch(),
    resume: () => {
      if (active) {
        const next = { ...active, online: undefined, livePlan: undefined }
        save(next)
        setSaved(next)
      }
    },
    select: (ids: number[]) => setSelection({ scan: scan?.id, ids }),
    submit: (plan?: string, retry = false) => { choose.reset(); start.mutate({ plan_id: plan, retry_job: retry ? active?.online : undefined }) },
    choose: (track: number, key: string) => choose.mutate({ track, key }),
    cancel: () => {
      if (progress) cancel.mutate(progress.id, { onSuccess: () => void current.refetch() })
    },
    pending: choose.isPending || start.isPending || cancel.isPending,
    running: !!active && !local.error && !current.error && (!progress || progress.status === 'running'),
    canRefresh: !!current.error,
    error: choose.error || start.error || cancel.error || local.error || online.error,
    plan: !active?.livePlan && (!start.isPending || start.variables?.plan_id) && !choose.error && !local.error && progress?.reason !== 'rescan' ? local.data?.plan : undefined,
    matches: online.data?.plan?.items,
  }
}
