import { apiRequest } from './client'
import type { APIRequestLog, ApplicationLog, AuditLog, ConnectionTestResult, CreateConnectionInput, DirectoryLevel, JobRecordSettings, JobStatus, LibraryType, LocalStorageStatus, LogCleanupStats, LogSettings, LogType, MediaCandidate, OpenListConnection, Page, ScanRun, ScrapeBatchRun, ScrapeJob, ScrapeJobOperation, ScrapePreview, ScrapingSettings, ScrapingSettingsInput, ScrapeTarget, TargetInput, TMDBSearchResult, TokenResponse, UpdateConnectionInput, User } from './types'

export const authApi = {
  login: (body: { username: string; password: string }) => apiRequest<TokenResponse>('/api/auth/login', { method: 'POST', body, auth: false }),
  profile: () => apiRequest<User>('/api/user/profile'),
  logout: () => apiRequest<void>('/api/auth/logout', { method: 'POST' }),
  setupAdmin: (body: { username: string; password: string }) => apiRequest<TokenResponse>('/api/auth/setup-admin', { method: 'POST', body }),
}

export const connectionApi = {
  list: () => apiRequest<OpenListConnection[]>('/api/openlist-connections'),
  tree: (id: number, path?: string, refresh = false) => {
    const query = new URLSearchParams()
    if (path) query.set('path', path)
    if (refresh) query.set('refresh', 'true')
    return apiRequest<DirectoryLevel>(`/api/openlist-connections/${id}/tree?${query.toString()}`)
  },
  create: (body: CreateConnectionInput) => apiRequest<OpenListConnection>('/api/openlist-connections', { method: 'POST', body }),
  update: (id: number, body: UpdateConnectionInput) => apiRequest<OpenListConnection>(`/api/openlist-connections/${id}`, { method: 'PUT', body }),
  remove: (id: number) => apiRequest<void>(`/api/openlist-connections/${id}`, { method: 'DELETE' }),
  test: (id: number) => apiRequest<ConnectionTestResult>(`/api/openlist-connections/${id}/test`, { method: 'POST' }),
  rotateToken: (id: number, token: string) => apiRequest<OpenListConnection>(`/api/openlist-connections/${id}/rotate-token`, { method: 'POST', body: { token } }),
}

export interface MusicScan {
  id: string
  target_id: number
  status: string
  tracks?: { id: number; path: string; title?: string; artist?: string; album?: string; codec?: string; provider?: string; Confidence?: number }[]
  created_at?: string
  error?: string
}

export const targetApi = {
  list: () => apiRequest<ScrapeTarget[]>('/api/scrape-targets'),
  create: (body: TargetInput) => apiRequest<ScrapeTarget>('/api/scrape-targets', { method: 'POST', body }),
  update: (id: number, body: TargetInput) => apiRequest<ScrapeTarget>(`/api/scrape-targets/${id}`, { method: 'PUT', body }),
  remove: (id: number) => apiRequest<void>(`/api/scrape-targets/${id}`, { method: 'DELETE' }),
  tree: (id: number, path?: string, refresh = false) => {
    const query = new URLSearchParams()
    if (path) query.set('path', path)
    if (refresh) query.set('refresh', 'true')
    return apiRequest<DirectoryLevel>(`/api/scrape-targets/${id}/tree?${query.toString()}`)
  },
  scan: (id: number, refresh = true) => apiRequest<ScanRun>(`/api/scrape-targets/${id}/scans?refresh=${refresh}`, { method: 'POST' }),
  scanResult: (id: number, scanId: number) => apiRequest<ScanRun>(`/api/scrape-targets/${id}/scans/${scanId}`),
  candidates: (id: number, scanId?: number) => apiRequest<MediaCandidate[]>(`/api/scrape-targets/${id}/candidates${scanId ? `?scan_id=${scanId}` : ''}`),
  activeBatch: (id: number) => apiRequest<ScrapeBatchRun | null>(`/api/scrape-targets/${id}/batches/active`),
  startBatch: (id: number, body: { scan_id: number; include_scraped?: boolean }) => apiRequest<ScrapeBatchRun>(`/api/scrape-targets/${id}/batches`, { method: 'POST', body }),
  batchResult: (id: number, batchId: number) => apiRequest<ScrapeBatchRun>(`/api/scrape-targets/${id}/batches/${batchId}`),
  cancelBatch: (id: number, batchId: number) => apiRequest<ScrapeBatchRun>(`/api/scrape-targets/${id}/batches/${batchId}/cancel`, { method: 'POST' }),
  musicScan: (id: number) => apiRequest<MusicScan>(`/api/scrape-targets/${id}/music/scans`, { method: 'POST' }),
  musicScanResult: (id: number, scanId: string) => apiRequest<MusicScan>(`/api/scrape-targets/${id}/music/scans/${scanId}`),
  // The server omits data when no scan exists. Query results must not be undefined.
  musicLatestScan: async (id: number) => (await apiRequest<MusicScan | null | undefined>(`/api/scrape-targets/${id}/music/scans`)) ?? null,
}

export const localStorageApi = {
  status: () => apiRequest<LocalStorageStatus & { video_roots: LocalStorageStatus[]; music_roots: LocalStorageStatus[] }>('/api/local-storage/status'),
  tree: (library_type: LibraryType, root: string, path: string, signal: AbortSignal) =>
    apiRequest<DirectoryLevel>(`/api/local-storage/tree?${new URLSearchParams({ library_type, root, path })}`, { signal }),
}

export const settingsApi = {
  scraping: () => apiRequest<ScrapingSettings>('/api/settings/scraping'),
  saveScraping: (body: ScrapingSettingsInput) => apiRequest<ScrapingSettings>('/api/settings/scraping', { method: 'PUT', body }),
  testTMDB: () => apiRequest<{ ok: boolean }>('/api/settings/scraping/test-tmdb', { method: 'POST' }),
  testAI: () => apiRequest<{ ok: boolean }>('/api/settings/scraping/test-ai', { method: 'POST' }),
}

export const previewApi = {
  search: (targetId: number, body: { candidate_id: number; manual?: boolean; title?: string; year?: number }) => apiRequest<TMDBSearchResult[]>(`/api/scrape-targets/${targetId}/previews/search`, { method: 'POST', body }),
  create: (targetId: number, body: { candidate_id: number; tmdb_id?: number; title?: string; year?: number; movie_version_labels?: Record<string, string> }) => apiRequest<ScrapePreview>(`/api/scrape-targets/${targetId}/previews`, { method: 'POST', body }),
  get: (targetId: number, previewId: number) => apiRequest<ScrapePreview>(`/api/scrape-targets/${targetId}/previews/${previewId}`),
}

export const jobApi = {
  list: (status?: JobStatus | '', page = 1, size = 50) => apiRequest<Page<ScrapeJob>>(`/api/scrape-jobs?${new URLSearchParams({ ...(status ? { status } : {}), page: String(page), size: String(size) })}`),
  settings: () => apiRequest<JobRecordSettings>('/api/scrape-jobs/settings'),
  saveSettings: (retentionDays: number) => apiRequest<JobRecordSettings>('/api/scrape-jobs/settings', { method: 'PUT', body: { retention_days: retentionDays } }),
  get: (id: number) => apiRequest<ScrapeJob>(`/api/scrape-jobs/${id}`),
  operations: (id: number) => apiRequest<ScrapeJobOperation[]>(`/api/scrape-jobs/${id}/operations`),
  submit: (targetId: number, body: { preview_id: number; rename_media: boolean; confirm_directory_fingerprint: string }, key: string) => apiRequest<ScrapeJob>(`/api/scrape-targets/${targetId}/jobs`, { method: 'POST', headers: { 'Idempotency-Key': key }, body }),
  retry: (id: number) => apiRequest<ScrapeJob>(`/api/scrape-jobs/${id}/retry`, { method: 'POST' }),
  cancel: (id: number) => apiRequest<ScrapeJob>(`/api/scrape-jobs/${id}/cancel`, { method: 'POST' }),
}

export const logApi = {
  api: (query = '') => apiRequest<Page<APIRequestLog>>(`/api/admin/logs${query ? `?${query}` : ''}`),
  application: (query = '') => apiRequest<Page<ApplicationLog>>(`/api/admin/application-logs${query ? `?${query}` : ''}`),
  audit: (query = '') => apiRequest<Page<AuditLog>>(`/api/admin/audit-logs${query ? `?${query}` : ''}`),
  settings: () => apiRequest<LogSettings>('/api/admin/logs/settings'),
  saveSettings: (retentionDays: number) => apiRequest<LogSettings>('/api/admin/logs/settings', { method: 'PUT', body: { retention_days: retentionDays } }),
  clear: (type: LogType) => apiRequest<LogCleanupStats>(`/api/admin/logs/${type}`, { method: 'DELETE' }),
}
