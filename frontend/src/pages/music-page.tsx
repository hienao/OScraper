import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useMutation, useQuery } from '@tanstack/react-query'
import { apiRequest } from '@/api/client'
import { targetApi } from '@/api/services'
import type { ScrapeTarget } from '@/api/types'

interface Plan {
  id: string
  target_id?: number
  read_only: boolean
  items: { source: string; target: string; warnings?: string[]; candidates?: { Title: string; Artist: string; Confidence: number }[] }[]
}

export function MusicPage() {
  const [params] = useSearchParams()
  const raw = params.get('target_id')
  if (raw !== null && (!/^[1-9]\d*$/.test(raw) || !Number.isSafeInteger(Number(raw)))) return <p role="alert">目标 ID 无效</p>
  return <MusicProcessor key={raw ?? 'legacy'} id={Number(raw)} />
}

function MusicProcessor({ id }: { id: number }) {
  const [root, setRoot] = useState<string>()
  const [selectedMode, setMode] = useState('rename')
  const target = useQuery({
    queryKey: ['music-target', id], enabled: !!id,
    queryFn: () => apiRequest<ScrapeTarget>(`/api/scrape-targets/${id}`),
  })
  const local = target.data?.source_type === 'local' && target.data.enabled && target.data.library_type === 'music'
  const rename = !id || target.data?.rename_enabled
  const mode = rename ? selectedMode : 'tags'
  const roots = useQuery({
    queryKey: ['music-roots', id], enabled: !id || local,
    queryFn: () => apiRequest<{ roots: string[] }>(id ? `/api/music/roots?target_id=${id}` : '/api/music/roots'),
  })
  const path = root ?? roots.data?.roots[0] ?? ''
  const latest = useQuery({
    queryKey: ['music-scan', id], enabled: local,
    queryFn: () => targetApi.musicLatestScan(id),
    refetchInterval: q => q.state.data?.status === 'running' ? 1000 : false,
  })
  const preview = useMutation({
    mutationFn: async () => {
      const result = await apiRequest<Plan>('/api/music/preview', {
        method: 'POST', body: id ? { target_id: id, mode } : { paths: [path], mode },
      })
      if ((result.target_id ?? 0) !== id) throw new Error('预览目标不匹配')
      return result
    },
  })
  const plan = preview.data
  const execute = useMutation({
    mutationFn: (planId: string) => apiRequest('/api/music/execute', {
      method: 'POST', body: { target_id: id || undefined, plan_id: planId, confirm: true },
    }),
    onSuccess: () => preview.reset(),
  })
  if (target.error) return <p role="alert">{target.error.message}</p>
  if (id && !target.data) return <p>加载中…</p>
  if (target.data?.source_type === 'openlist') return <p>远程音乐扫描暂不支持，仅限只读</p>
  if (id && !local) return <p role="alert">音乐目标不可用</p>
  const scan = latest.data
  const busy = preview.isPending || execute.isPending
  const error = roots.error || latest.error || preview.error || execute.error
  function reset() { preview.reset(); execute.reset() }
  return <main className="page-stack">
    <h1>音乐整理 · {id ? `目标 #${id}` : '兼容模式'}</h1>
    {scan && <p>最近扫描：{scan.status} · {scan.tracks?.length ?? 0} 首 {scan.error}</p>}
    <ul>{scan?.tracks?.map(track => <li key={track.id}>{track.title || track.path} · {track.artist || '未知艺术家'}</li>)}</ul>
    {id ? <p>目标目录：{target.data?.root_path}</p> : <label>本地目录<input disabled={busy} value={path} onChange={e => { reset(); setRoot(e.target.value) }} /></label>}
    <label>执行模式<select disabled={busy} value={mode} onChange={e => { reset(); setMode(e.target.value) }}>
      <option disabled={!rename} value="rename">只重命名</option><option value="tags">只改标签</option><option disabled={!rename} value="tags_and_rename">标签+重命名</option>
    </select></label>
    <p>MP3、FLAC 和 M4A 支持标签写入，OGG/Opus/WAV 当前仅可扫描和重命名。</p>
    <button disabled={busy || (!id && !path) || scan?.status === 'running'} onClick={() => { execute.reset(); preview.mutate() }}>扫描并生成预览</button>
    {error && <p role="alert">{error.message}</p>}
    {plan && <ul>{plan.items?.map(item => <li key={item.source}>
      {item.source} → {item.target} {item.warnings?.join(' ')}
      {item.candidates?.map((c, i) => <p key={i}>{c.Title} · {c.Artist} · 置信度 {c.Confidence}</p>)}
    </li>)}</ul>}
    {plan && !plan.read_only && !!plan.items?.length && <button disabled={busy} onClick={() => execute.mutate(plan.id)}>确认执行</button>}
    {execute.isSuccess && <p role="status">执行完成</p>}
  </main>
}
