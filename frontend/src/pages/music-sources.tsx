import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Button } from '@appica/ui-react/button'
import { Panel } from '@/components/common/panel'
import { CheckboxField } from '@/components/common/checkbox-field'
import { Message } from '@/components/common/message'
import { apiRequest } from '@/api/client'

type Source = { name: string; enabled: boolean; configured: boolean; builtin: boolean; resume_at?: string; reason?: string }
type Settings = { providers: Source[] }
const path = '/api/music/providers'
const control = 'min-h-11 sm:min-h-9'

export function MusicSources() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<Source[]>()
  const query = useQuery({ queryKey: [path], queryFn: () => apiRequest<Settings>(path), retry: false })
  const rows = draft ?? query.data?.providers ?? []
  const save = useMutation({
    mutationFn: () => apiRequest<Settings>(path, { method: 'PUT', body: { providers: rows.map(({ name, enabled }) => ({ name, enabled })) } }),
    onSuccess: data => { client.setQueryData([path], data); setDraft(undefined) },
  })
  const test = useMutation({
    mutationFn: (name: string) => apiRequest<{ ok: boolean; reason: string }>(path + '/' + encodeURIComponent(name) + '/test', { method: 'POST' }),
    onSettled: () => void query.refetch(),
  })
  function move(i: number, delta: number) {
    const next = [...rows]
    next.splice(i + delta, 0, ...next.splice(i, 1))
    setDraft(next)
  }
  const error = query.error || save.error || test.error
  return <Panel title={t('music.sources')} description={t('music.order')}>
    <div className="min-w-0 space-y-3 [overflow-wrap:anywhere]">
      {error && <Message variant="error">{error.message}</Message>}
      {query.isPending && t('common.loading')}
      {rows.map(({ name, enabled, configured, builtin }, i) => {
        const label = t('music.' + name, { defaultValue: name })
        const health = query.data?.providers.find(row => row.name === name)
        return <div key={name} className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b border-neutral-200 pb-3 dark:border-neutral-800">
          <CheckboxField label={label} description={configured ? t(builtin ? 'music.builtin' : 'music.gateway') : undefined} checked={enabled} disabled={!configured || save.isPending}
            onCheckedChange={value => setDraft(rows.map(row => row.name === name ? { ...row, enabled: value } : row))} />
          <div className="flex flex-wrap gap-2">
            {[-1, 1].map(delta => <Button key={delta} variant="outline" className={control + ' min-w-11'}
              aria-label={t(delta < 0 ? 'music.up' : 'music.down') + ' ' + label}
              disabled={save.isPending || !rows[i + delta]} onClick={() => move(i, delta)}>{delta < 0 ? '↑' : '↓'}</Button>)}
            <Button variant="outline" className={control} aria-label={t('music.probe') + ' ' + label} disabled={!configured || test.isPending}
              onClick={() => test.mutate(name)}>{test.isPending && test.variables === name ? t('settings.testing') : t('music.probe')}</Button>
          </div>
          {!configured && <p className="w-full text-sm">{t('music.unconfigured', { name: name.toUpperCase() })}</p>}
          {health?.resume_at && new Date(health.resume_at).getTime() > Date.now() && <p className="w-full">{health.reason} · {t('music.resume')} {new Date(health.resume_at).toLocaleString()}</p>}
          {test.variables === name && test.data && <p role="status" className="w-full">{test.data.ok ? t('music.reachable') : test.data.reason}</p>}
        </div>
      })}
      <div className="flex flex-wrap items-center justify-end gap-3">
        {!draft && save.isSuccess && <span role="status">{t('music.saved')}</span>}
        <Button className={control} disabled={!draft || save.isPending} onClick={() => save.mutate()}>{t('music.saveSources')}</Button>
      </div>
    </div>
  </Panel>
}
