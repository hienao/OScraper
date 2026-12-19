import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { i18n } from '@/i18n'
import { TargetsPage } from './targets-page'

const mocks = vi.hoisted(() => ({
  targetList: vi.fn(),
  targetScan: vi.fn(),
  targetTree: vi.fn(),
  activeBatch: vi.fn(),
  scanResult: vi.fn(),
  targetStartBatch: vi.fn(),
  targetBatchResult: vi.fn(),
  targetCancelBatch: vi.fn(),
  connectionList: vi.fn(),
  connectionTree: vi.fn(),
  localStatus: vi.fn(),
  previewSearch: vi.fn(),
  previewCreate: vi.fn(),
}))

vi.mock('@/api/services', () => ({
  targetApi: {
    list: mocks.targetList,
    create: vi.fn(), update: vi.fn(), remove: vi.fn(), tree: mocks.targetTree,
    scan: mocks.targetScan, activeBatch: mocks.activeBatch, scanResult: mocks.scanResult, candidates: vi.fn(),
    startBatch: mocks.targetStartBatch, batchResult: mocks.targetBatchResult, cancelBatch: mocks.targetCancelBatch,
  },
  connectionApi: { list: mocks.connectionList, tree: mocks.connectionTree },
  localStorageApi: { status: mocks.localStatus, tree: vi.fn() },
  previewApi: { search: mocks.previewSearch, create: mocks.previewCreate },
  jobApi: { submit: vi.fn() },
}))

beforeAll(() => {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false, media: query, onchange: null,
      addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(), dispatchEvent: vi.fn(),
    })),
  })
})

beforeEach(async () => {
  vi.clearAllMocks()
  await i18n.changeLanguage('zh-CN')
  mocks.targetList.mockResolvedValue([{
    id: 2, source_type: 'local', connection_name: '本地存储', name: '已删除目录', root_path: '/media/removed',
    library_type: 'movie', rename_enabled: false, enabled: true, created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
  }])
  mocks.connectionList.mockResolvedValue([])
  mocks.localStatus.mockResolvedValue({ root: '/media', mounted: true, readable: true, writable: true, free_bytes: 1, total_bytes: 1, uid: 1000, gid: 1000, groups: [1000] })
  mocks.connectionTree.mockResolvedValue({ root_path: '/media', path: '/media', entries: [], warnings: [] })
  mocks.targetScan.mockResolvedValue({
    id: 8, target_id: 2, status: 'failed', candidate_count: 0, video_count: 0, scraped_candidate_count: 0,
    error_code: 'local.path_unavailable', error_message: 'The directory does not exist. Please select a directory again', created_at: new Date().toISOString(),
  })
  mocks.activeBatch.mockResolvedValue(null)
  mocks.targetStartBatch.mockResolvedValue({ id: 5, target_id: 2, actor_id: 7, scan_id: 8, status: 'running', total_count: 2, submitted_count: 0, skipped_count: 0, failed_count: 0, include_scraped: false, created_at: new Date().toISOString(), items: [] })
  mocks.targetBatchResult.mockResolvedValue({
    id: 5, target_id: 2, actor_id: 7, scan_id: 8, status: 'succeeded', total_count: 2, submitted_count: 1, skipped_count: 1, failed_count: 0,
    include_scraped: false, created_at: new Date().toISOString(),
    items: [
      { id: 1, batch_id: 5, candidate_id: 11, path: '/media/Dune', tmdb_id: 447365, job_id: 77, status: 'submitted', created_at: new Date().toISOString(), updated_at: new Date().toISOString() },
      { id: 2, batch_id: 5, candidate_id: 12, path: '/media/Aliens', status: 'skipped', skip_reason: 'multiple_matches', detail: 'TMDB returned 2 results', created_at: new Date().toISOString(), updated_at: new Date().toISOString() },
    ],
  })
  mocks.targetCancelBatch.mockResolvedValue({ id: 5, target_id: 2, actor_id: 7, scan_id: 8, status: 'canceled', total_count: 2, submitted_count: 0, skipped_count: 2, failed_count: 0, include_scraped: false, created_at: new Date().toISOString(), items: [] })
})

const batchCandidates = [
  { id: 11, scan_id: 8, target_id: 2, path: '/media/Dune', kind: 'movie', fingerprint: 'f1', representative_file: 'Dune.mkv', parsed_title: 'Dune', year: 2021, confidence: 90, video_count: 1, scraped: false, status: 'ready', created_at: new Date().toISOString() },
  { id: 12, scan_id: 8, target_id: 2, path: '/media/Aliens', kind: 'movie', fingerprint: 'f2', representative_file: 'Aliens.mkv', parsed_title: 'Aliens', year: 1986, confidence: 85, video_count: 1, scraped: false, status: 'ready', created_at: new Date().toISOString() },
  { id: 13, scan_id: 8, target_id: 2, path: '/media/Old', kind: 'movie', fingerprint: 'f3', representative_file: 'Old.mkv', parsed_title: 'Old', year: 2021, confidence: 80, video_count: 1, scraped: true, status: 'ready', created_at: new Date().toISOString() },
]

it('translates a stored missing-directory scan failure into actionable text', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  render(<MemoryRouter><QueryClientProvider client={client}><TargetsPage /></QueryClientProvider></MemoryRouter>)

  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))

  expect(await screen.findByText('目录不存在，请重新选择目录。')).toBeInTheDocument()
})

it('shows the offending path separator without blocking safe directory browsing', async () => {
  const unsafeName = '02.哈利波特8部合集[兽组十年站庆第02弹] /英国台粤DTS:XMA7.1/导评音轨&视觉描述'
  mocks.connectionList.mockResolvedValue([{
    id: 1, name: '115', base_url: 'http://openlist.example', username: 'owner', base_path: '/media',
    qps_limit: 5, qpm_limit: 120, enabled: true, has_token: true, token_mask: '***', last_test_ok: true,
    created_at: new Date().toISOString(), updated_at: new Date().toISOString(),
  }])
  mocks.connectionTree.mockResolvedValue({
    root_path: '/media', path: '/media',
    entries: [{ name: 'Movies', path: '/media/Movies', is_dir: true, size: 0 }],
    warnings: [{ code: 'openlist.unsafe_entry_skipped', name: unsafeName, reason: 'path_separator', invalid_character: '/' }],
  })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  render(<MemoryRouter><QueryClientProvider client={client}><TargetsPage /></QueryClientProvider></MemoryRouter>)

  await waitFor(() => expect(client.getQueryData(['connections'])).toBeDefined())
  fireEvent.click(await screen.findByRole('button', { name: '添加目标' }))
  fireEvent.click(await screen.findByRole('button', { name: '选择' }))

  expect(await screen.findByText('已跳过 1 个条目：名称包含路径分隔符“/”。请在 OpenList 的 filename_char_mapping 中配置 {"/":"|"}，然后刷新目录。')).toBeInTheDocument()
  expect(screen.getByTitle(unsafeName)).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Movies' })).toBeInTheDocument()
})

function renderTargets(client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })) {
  return render(<MemoryRouter><QueryClientProvider client={client}><TargetsPage /></QueryClientProvider></MemoryRouter>)
}

function mockSucceededScan() {
  mocks.targetScan.mockResolvedValue({
    id: 8, target_id: 2, status: 'succeeded', candidate_count: 3, video_count: 3, scraped_candidate_count: 1,
    created_at: new Date().toISOString(), candidates: batchCandidates,
  })
}

it('scrapes all media with a unique match and shows per-item skip reasons', async () => {
  mockSucceededScan()
  renderTargets()

  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  fireEvent.click(await screen.findByRole('button', { name: '全部刮削' }))

  // The scan dialog defaults to showing only unscraped media.
  expect(screen.queryByText('Old')).not.toBeInTheDocument()
  expect(screen.getByText('Dune')).toBeInTheDocument()
  expect(screen.getByText('Aliens')).toBeInTheDocument()
  expect(await screen.findByText(/将对 2 个媒体逐个匹配 TMDB/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: '开始刮削' }))

  await waitFor(() => expect(mocks.targetStartBatch).toHaveBeenCalledWith(2, { scan_id: 8, include_scraped: false }))
  expect(await screen.findByText('已提交 1 · 已跳过 1 · 失败 0')).toBeInTheDocument()
  expect(screen.getByText('已跳过 · 多个 TMDB 匹配结果')).toBeInTheDocument()
  expect(screen.getByText('已提交作业')).toBeInTheDocument()
})

it('re-scrapes already scraped media only when the option is enabled', async () => {
  mockSucceededScan()
  renderTargets()

  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  fireEvent.click(await screen.findByRole('button', { name: '全部刮削' }))

  expect(await screen.findByText(/将对 2 个媒体逐个匹配 TMDB/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('checkbox', { name: '同时重新刮削已刮削的媒体' }))
  expect(await screen.findByText(/将对 3 个媒体逐个匹配 TMDB/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: '开始刮削' }))

  await waitFor(() => expect(mocks.targetStartBatch).toHaveBeenCalledWith(2, { scan_id: 8, include_scraped: true }))
})

it('stops a running scrape batch and shows the canceled summary', async () => {
  mockSucceededScan()
  const client = new QueryClient()
  const running = { id: 5, target_id: 2, scan_id: 8, status: 'running', total_count: 2, submitted_count: 1, skipped_count: 0, failed_count: 0, items: [] }
  let resolveLate!: (value: typeof running) => void
  const late = new Promise<typeof running>((resolve) => { resolveLate = resolve })
  mocks.targetBatchResult.mockResolvedValueOnce(running).mockReturnValue(late)
  mocks.targetCancelBatch.mockResolvedValue({ ...running, status: 'canceled', skipped_count: 1 })
  renderTargets(client)

  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  fireEvent.click(await screen.findByRole('button', { name: '全部刮削' }))
  fireEvent.click(await screen.findByRole('button', { name: '开始刮削' }))

  expect(await screen.findByText(/剩余 1 个。停止后/)).toBeInTheDocument()
  const queryKey = ['target-batch', 2, 5]
  void client.refetchQueries({ queryKey })
  await waitFor(() => expect(mocks.targetBatchResult).toHaveBeenCalledTimes(2))
  const stop = screen.getByRole('button', { name: '停止' })
  for (const button of screen.getAllByRole('button', { name: /TMDB 预览/ })) {
    expect(button).toBeDisabled()
  }
  fireEvent.click(stop)

  await waitFor(() => expect(mocks.targetCancelBatch).toHaveBeenCalledWith(2, 5))
  expect(await screen.findByText(/已手动停止。已提交|已手动停止。 已提交/)).toBeInTheDocument()
  await act(async () => { resolveLate(running); await late })
  expect(client.getQueryData(queryKey)).toMatchObject({ status: 'canceled' })
  expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument()
  expect(screen.getByText('已提交 1 · 已跳过 1 · 失败 0')).toBeInTheDocument()
})

it('lets the user edit movie version labels and rebuild the preview', async () => {
  const candidate = { ...batchCandidates[0], tmdb_id: 447365, video_count: 2 }
  mocks.targetScan.mockResolvedValue({
    id: 8, target_id: 2, status: 'succeeded', candidate_count: 1, video_count: 2, scraped_candidate_count: 0,
    created_at: new Date().toISOString(), candidates: [candidate],
  })
  const versionPaths = ['/media/Dune.2021.2160p.mkv', '/media/Dune.2021.1080p.mkv']
  mocks.previewCreate.mockResolvedValue({
    id: 20, target_id: 2, candidate_id: 11, fingerprint: 'f1', expires_at: new Date().toISOString(), created_at: new Date().toISOString(),
    match: { id: 447365, media_type: 'movie', title: 'Dune', original_title: 'Dune', year: 2021, overview: '', poster_url: '', backdrop_url: '', vote_average: 8, genres: [], studios: [] },
    plan: {
      read_only: true, ready: true, rename_allowed: true, organize_flat_movie: true, source_path: versionPaths[0], scrape_marker_path: '/media/Dune/.oscraper-scraped.v1', proposed_directory_name: 'Dune', proposed_directory_path: '/media/Dune',
      proposed_directory_creates: ['/media/Dune'], proposed_directory_renames: [], proposed_file_renames: [], generated_files: ['/media/Dune/movie.nfo'], artifacts: [], episode_files: [], skipped_episodes: [], warnings: [], conflicts: [],
      movie_versions: [
        { source_path: versionPaths[0], target_path: '/media/Dune/Dune - 2160p.mkv', label: '2160p', label_source: 'probe', streams: { width: 3840, height: 1608, dynamic_range: 'Dolby Vision', video_codec: 'HEVC', audio: [{ codec: 'AAC', language: 'eng' }, { codec: 'DTS', language: 'zho' }], duration_seconds: 7012 } },
        { source_path: versionPaths[1], target_path: '/media/Dune/Dune - 1080p.mkv', label: '1080p', label_source: 'resolution', probe_failed: true },
      ],
    },
  })
  renderTargets()

  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  fireEvent.click(await screen.findByRole('button', { name: 'TMDB 预览' }))
  const inputs = await screen.findAllByLabelText('版本标签')
  expect(screen.getByText(/3840×1608 · Dolby Vision · HEVC · AAC eng · DTS zho · 1:56:52/)).toBeInTheDocument()
  expect(screen.getByText(/无法读取媒体参数/)).toBeInTheDocument()
  fireEvent.change(inputs[0], { target: { value: '2160p Remux' } })
  fireEvent.click(screen.getByRole('button', { name: '应用标签' }))

  await waitFor(() => expect(mocks.previewCreate).toHaveBeenLastCalledWith(2, {
    candidate_id: 11,
    tmdb_id: 447365,
    movie_version_labels: { [versionPaths[0]]: '2160p Remux', [versionPaths[1]]: '1080p' },
  }))
})

it('restores the active scan and isolates progress when switching targets', async () => {
  const [first] = await mocks.targetList()
  mocks.targetList.mockResolvedValue([first, { ...first, id: 3, name: '另一目标' }])
  mocks.activeBatch.mockResolvedValueOnce({ id: 5, target_id: 2, scan_id: 8, status: 'pending', total_count: 2, submitted_count: 0, skipped_count: 0, failed_count: 0, items: [] })
  mocks.scanResult.mockResolvedValue({ id: 8, target_id: 2, status: 'succeeded', candidates: batchCandidates })
  mocks.targetBatchResult.mockImplementation(() => new Promise(() => {}))
  mocks.targetScan.mockResolvedValue({ id: 9, target_id: 3, status: 'succeeded', candidates: [] })
  renderTargets()
  fireEvent.click((await screen.findAllByRole('button', { name: '扫描媒体' }))[0])
  expect(await screen.findByText('Dune')).toBeInTheDocument()
  expect(mocks.scanResult).toHaveBeenCalledWith(2, 8)
  expect(mocks.targetScan).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: '停止' })).toBeEnabled()
  fireEvent.click(screen.getAllByRole('button', { name: '关闭' }).at(-1)!)
  fireEvent.click((await screen.findAllByRole('button', { name: '扫描媒体' }))[1])
  await waitFor(() => expect(mocks.targetScan).toHaveBeenCalledWith(3))
  expect(screen.queryByText('Dune')).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument()
  expect(mocks.targetBatchResult).not.toHaveBeenCalledWith(3, 5)
})

it('distinguishes a TMDB rate limit from a manual stop', async () => {
  mockSucceededScan()
  mocks.targetBatchResult.mockResolvedValue({ id: 5, target_id: 2, scan_id: 8, status: 'failed', error_code: 'batch.rate_limited', total_count: 6, submitted_count: 0, skipped_count: 1, failed_count: 5, items: [{ candidate_id: 11, status: 'skipped', skip_reason: 'rate_limited' }] })
  renderTargets()
  for (const name of ['扫描媒体', '全部刮削', '开始刮削']) fireEvent.click(await screen.findByRole('button', { name }))
  expect(await screen.findByText(/因 TMDB 连续限流已中止/)).toBeInTheDocument()
  expect(screen.getByText('已跳过 · TMDB 限流')).toBeInTheDocument()
})

const nezha = { ...batchCandidates[0], parsed_title: '哪吒之魔童闹海', year: 2025, path: '/media/movie/哪吒之魔童闹海 (2025) {tmdbid=980477}' }
const feature = { id: 980477, title: nezha.parsed_title, year: 2025, vote_average: 8 }
const documentary = { id: 1432009, title: '不破不立：哪吒之魔童闹海幕后纪录片', year: 2025, vote_average: 9 }

async function openMatch(knownID: boolean) {
  mocks.targetScan.mockResolvedValue({
    id: 8, target_id: 2, status: 'succeeded', candidate_count: 1, video_count: 1, scraped_candidate_count: 0,
    created_at: new Date().toISOString(), candidates: [{ ...nezha, tmdb_id: knownID ? feature.id : undefined }],
  })
  renderTargets()
  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  fireEvent.click(await screen.findByRole('button', { name: 'TMDB 预览' }))
}

it('repeats an unchanged query without default filtering and allows a different selection', async () => {
  mocks.previewSearch.mockResolvedValueOnce([feature]).mockResolvedValueOnce([feature, documentary])
  mocks.previewCreate.mockRejectedValueOnce(new Error('TMDB unavailable'))
  await openMatch(false)
  await screen.findByRole('button', { name: '使用该匹配' })
  const query = { candidate_id: 11, title: nezha.parsed_title, year: 2025 }
  expect(mocks.previewSearch).toHaveBeenCalledWith(2, { ...query, manual: false })
  expect(screen.queryByText(documentary.title)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '搜索 TMDB' }))
  expect(await screen.findByText(documentary.title)).toBeInTheDocument()
  expect(mocks.previewSearch).toHaveBeenLastCalledWith(2, { ...query, manual: true })
  expect(mocks.previewCreate).not.toHaveBeenCalled()
  fireEvent.click(screen.getAllByRole('button', { name: '使用该匹配' })[1])
  await screen.findByText(/TMDB unavailable/)
  expect(mocks.previewCreate).toHaveBeenCalledWith(2, expect.objectContaining({ tmdb_id: documentary.id }))
})

it('keeps a manual recovery path after a failed ID lookup', async () => {
  mocks.previewCreate.mockRejectedValueOnce(new Error('TMDB media item was not found'))
  mocks.previewSearch.mockResolvedValueOnce([feature, documentary])
  await openMatch(true)
  await screen.findByText(/请核对片名和年份/)
  expect(mocks.previewCreate).toHaveBeenCalledWith(2, expect.objectContaining({ tmdb_id: feature.id }))
  expect(mocks.previewSearch).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('年份'), { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: '搜索 TMDB' }))
  await screen.findByText(documentary.title)
  expect(mocks.previewSearch).toHaveBeenCalledWith(2, { candidate_id: 11, title: nezha.parsed_title, year: undefined, manual: true })
})

it('ignores a late ID preview after manual search', async () => {
  let reject!: (error: Error) => void
  mocks.previewCreate.mockReturnValueOnce(new Promise((_, fail) => { reject = fail }))
  mocks.previewSearch.mockResolvedValueOnce([documentary])
  await openMatch(true)
  await waitFor(() => expect(mocks.previewCreate).toHaveBeenCalled())
  fireEvent.click(screen.getByRole('button', { name: '搜索 TMDB' }))
  await screen.findByText(documentary.title)
  await act(async () => reject(new Error('stale lookup')))
  expect(screen.queryByText(/stale lookup/)).toBeNull()
  expect(screen.getByText(documentary.title)).toBeInTheDocument()
})

it('discards the previous candidate’s search after reopening the dialog', async () => {
  let resolve!: (results: typeof feature[]) => void
  mocks.previewSearch.mockReturnValueOnce(new Promise((done) => { resolve = done }))
    .mockResolvedValueOnce([{ ...feature, id: 679, title: 'Aliens', year: 1986 }])
  mocks.targetScan.mockResolvedValue({
    id: 8, target_id: 2, status: 'succeeded', candidate_count: 2, video_count: 2, scraped_candidate_count: 0,
    created_at: new Date().toISOString(), candidates: [nezha, batchCandidates[1]],
  })
  renderTargets()
  fireEvent.click(await screen.findByRole('button', { name: '扫描媒体' }))
  const buttons = await screen.findAllByRole('button', { name: 'TMDB 预览' })
  fireEvent.click(buttons[0])
  await waitFor(() => expect(mocks.previewSearch).toHaveBeenCalledTimes(1))
  fireEvent.click(screen.getAllByRole('button', { name: '关闭' })[0])
  fireEvent.click(buttons[1])
  await screen.findByRole('heading', { name: 'Aliens' })
  await act(async () => resolve([feature]))
  expect(screen.getByRole('heading', { name: 'Aliens' })).toBeInTheDocument()
  expect(screen.queryByRole('heading', { name: feature.title })).toBeNull()
})
