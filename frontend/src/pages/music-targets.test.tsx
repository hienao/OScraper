import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router-dom'
import { i18n } from '@/i18n'
import { removeAccessToken, writeAccessToken } from '@/lib/auth-token'
import { TargetsPage } from './targets-page'
import { MusicPage } from './music-page'

const target = { id: 7, name: '唱片库', library_type: 'music', root_path: '/music', source_type: 'local', enabled: true, rename_enabled: true }
const scan = { id: '11', target_id: 7, status: 'succeeded', tracks: [{ id: 1, title: '曲目甲', artist: '歌手甲' }] }
const plan = { scan_id: '11', id: 'plan7', target_id: 7, mode: 'rename', backup: true, read_only: false, items: [{ track_id: 1, source: 'a.mp3', target: 'b.mp3', candidates: [{ Title: '候选', Artist: '歌手甲', Provider: 'MusicBrainz', Confidence: 0.92 }] }] }
const base = '/api/scrape-targets'
const scans = `${base}/7/music/scans`
const preview = '/api/music/preview'
const jobs = '/api/music/preview-jobs'
const job = { id: 'p', target_id: 7, scan_id: '11', status: 'succeeded', total: 1, succeeded: 1, failed: 0, online: false, plan_id: plan.id }
const execute = '/api/music/execute'
const routes = new Map<string, () => Response | Promise<Response>>()
const requests: { key: string; body?: unknown; auth: string | null }[] = []
const response = (data: unknown) => Response.json({ code: 0, data })
function mock(key: string, data: unknown) { routes.set(key, () => response(data)) }
function calls(key: string) { return requests.filter(r => r.key === key) }
function pending(key: string) {
  let resolve!: (response: Response) => void
  const promise = new Promise<Response>(done => { resolve = done })
  routes.set(key, () => promise)
  return (data: unknown) => resolve(response(data))
}
function mount(path = '/targets') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const router = createMemoryRouter([
    { path: '/targets', element: <TargetsPage /> }, { path: '/music', element: <MusicPage /> },
  ], { initialEntries: [path] })
  const view = render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>)
  return { router, client, ...view }
}
const button = (name: string) => screen.findByRole('button', { name })
beforeEach(async () => {
  await i18n.changeLanguage('zh-CN')
  writeAccessToken('test')
  sessionStorage.clear()
  routes.clear()
  mock('POST ' + jobs, job)
  mock('GET ' + jobs + '/p', job)
  mock('GET ' + jobs + '/p/result', plan)
  mock('POST ' + jobs + '/p/cancel', { cancelled: true })
  requests.length = 0
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} }))
  vi.stubGlobal('fetch', async (path: string, init: RequestInit) => {
    const key = `${init.method ?? 'GET'} ${path}`
    requests.push({ key, body: init.body && JSON.parse(String(init.body)), auth: new Headers(init.headers).get('Authorization') })
    const handler = routes.get(key)
    if (!handler) throw new Error(key)
    return handler()
  })
  mock('GET ' + base, [target])
  mock('GET ' + base + '/7', target)
  mock('GET /api/openlist-connections', [])
  const status = (root: string) => ({ root, mounted: true, readable: true, writable: true, groups: [] })
  mock('GET /api/local-storage/status', { ...status('/media'), video_roots: [status('/media'), status('/movies')], music_roots: [status('/media/music'), status('/music')] })
  mock('GET ' + scans, scan)
  mock('GET /api/music/roots?target_id=7', { roots: ['/music'] })
  mock('POST ' + preview, plan)
  mock('POST ' + execute, { executed: true, plan_id: 'plan7' })
})
afterEach(() => {
  vi.unstubAllGlobals()
  removeAccessToken()
  expect(requests.filter(r => !routes.has(r.key))).toEqual([])
})

it('creates a local music target with the selected /music root', async () => {
  mock('POST ' + base, target)
  mount()
  await screen.findByText('唱片库')
  fireEvent.click(await button('添加目标'))
  fireEvent.change(await screen.findByPlaceholderText('电影库'), { target: { value: '新库' } })
  await selectOption('媒体类型', '音乐')
  mock(treeURL('music', '/music'), { root_path: '/music', path: '/music', entries: [] })
  fireEvent.click(await button('选择'))
  await waitFor(() => expect(screen.getByRole('button', { name: '使用此目录' })).toBeEnabled())
  fireEvent.click(await button('使用此目录'))
  expect(calls(treeURL('music', '/music'))).toHaveLength(1)
  fireEvent.click(await button('保存'))
  await screen.findByText('目标已保存')
  expect(calls('POST ' + base)[0].body).toEqual({ name: '新库', source_type: 'local', library_type: 'music', root_path: '/music', enabled: true, rename_enabled: false })
})

it('edits the music target without changing its type or path', async () => {
  mock('PUT ' + base + '/7', target)
  mount()
  fireEvent.click(await button('编辑'))
  expect(screen.getByRole('combobox', { name: '媒体类型' })).toHaveTextContent('音乐')
  fireEvent.change(screen.getByPlaceholderText('电影库'), { target: { value: '编辑库' } })
  fireEvent.click(await button('保存'))
  await screen.findByText('目标已保存')
  expect(calls('PUT ' + base + '/7')[0].body).toEqual({ name: '编辑库', source_type: 'local', library_type: 'music', root_path: '/music', enabled: true, rename_enabled: true })
})

it('blocks duplicate local scans and restores the count after reload without rescanning', async () => {
  mock('GET ' + scans, null)
  const finish = pending('POST ' + scans)
  const view = mount()
  fireEvent.click(await button('扫描音乐'))
  const busy = await button('扫描音乐…')
  expect(busy).toBeDisabled()
  fireEvent.click(busy)
  finish(scan)
  await screen.findByText(/扫描完成 · 1 首/)
  view.unmount()
  mock('GET ' + scans, scan)
  mount()
  await screen.findByText(/扫描完成 · 1 首/)
  expect(calls('GET ' + scans)).toHaveLength(2)
  expect(calls('POST ' + scans)).toHaveLength(1)
})

it('shows a rejected scan and allows retry after a failed snapshot', async () => {
  mock('GET ' + scans, { ...scan, status: 'failed', error: '无法读取目录' })
  routes.set('POST ' + scans, () => Response.json({ code: -1, message: '没有访问权限' }, { status: 403 }))
  mount()
  await screen.findByText(/无法读取目录/)
  fireEvent.click(await button('扫描音乐'))
  await screen.findByText('没有访问权限')
  expect(await button('扫描音乐')).toBeEnabled()
})

it('opens the correct target and executes only its explicitly confirmed preview', async () => {
  mock('GET ' + jobs + '/p/result', { ...plan, mode: 'tags', items: [{ ...plan.items[0], candidates: [] }] })
  const { router } = mount()
  fireEvent.click(await button('打开音乐处理'))
  await screen.findByText('曲目甲 · 歌手甲')
  expect(calls('GET /api/music/roots?target_id=7')).toHaveLength(1)
  expect(router.state.location.search).toBe('?target_id=7')
  expect(screen.queryByLabelText('本地目录')).toBeNull()
  await selectOption('执行模式', '只改标签')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  expect(screen.queryByText(/MusicBrainz.*候选/)).toBeNull()
  const match = { ...job, id: 'm', online: true }
  mock('POST ' + jobs, match)
  mock('GET ' + jobs + '/m', match)
  mock('GET ' + jobs + '/m/result', { ...plan, mode: 'tags', items: [{ ...plan.items[0], source: 'ignored.mp3' }] })
  fireEvent.click(await button('在线匹配候选'))
  await screen.findByText(/MusicBrainz.*候选.*置信度 92%/)
  expect(screen.queryByText('ignored.mp3')).toBeNull()
  expect(screen.getByText('路径不变')).toBeVisible()
  expect(calls('POST ' + scans)).toHaveLength(0)
  expect(calls('POST ' + jobs)[0].body).toEqual({ target_id: 7, scan_id: '11', track_ids: [1], mode: 'tags', backup: true })
  expect(calls('POST ' + execute)).toHaveLength(0)
  fireEvent.click(await button('确认执行'))
  await screen.findByText('执行完成')
  expect(calls('POST ' + execute).map(r => r.body)).toEqual([{ target_id: 7, plan_id: 'plan7', confirm: true }])
  expect(requests.every(r => r.auth === 'Bearer test')).toBe(true)
  expect(screen.queryByText('确认执行')).toBeNull()
})

it('ignores late preview data when switching targets', async () => {
  const finish = pending('POST ' + jobs)
  mock('GET /api/music/roots?target_id=8', { roots: ['/music'] })
  mock('GET ' + base + '/8', { ...target, id: 8 })
  mock('GET ' + base + '/8/music/scans', { ...scan, target_id: 8, tracks: [{ id: 2, title: '曲目乙', artist: '歌手乙' }] })
  const { router, client } = mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await waitFor(() => expect(calls('POST ' + jobs)).toHaveLength(1))
  await act(async () => { await router.navigate('/music?target_id=8') })
  await screen.findByText('曲目乙 · 歌手乙')
  finish(job)
  await waitFor(() => expect(client.isMutating()).toBe(0))
  expect(screen.getByText('曲目乙 · 歌手乙')).toBeVisible()
  expect(screen.queryByText(/曲目甲|确认执行|MusicBrainz/)).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})

it('keeps OpenList read-only on both the target card and direct music route', async () => {
  const remote = { ...target, source_type: 'openlist', connection_id: 1 }
  mock('GET ' + base, [remote])
  mock('GET ' + base + '/7', remote)
  const { router } = mount()
  expect(await button('扫描音乐')).toBeDisabled()
  expect(screen.queryByText('扫描媒体')).toBeNull()
  expect(screen.getByText(/远程音乐扫描暂不支持/)).toBeVisible()
  await act(async () => { await router.navigate('/music?target_id=7') })
  await screen.findByText(/远程音乐扫描暂不支持/)
  expect(screen.queryByRole('button')).toBeNull()
  expect(requests.some(r => r.key.startsWith('POST'))).toBe(false)
})

it('retains guarded path preview and confirmation on the legacy route', async () => {
  mock('GET /api/music/roots', { roots: ['/music'] })
  mock('POST ' + preview, { ...plan, target_id: undefined })
  mount('/music')
  await screen.findByText(/兼容模式/)
  fireEvent.change(screen.getByRole('textbox', { name: '本地目录' }), { target: { value: '/music/live' } })
  fireEvent.click(await button('生成预览'))
  fireEvent.click(await button('确认执行'))
  await screen.findByText('执行完成')
  expect(calls('POST ' + preview)[0].body).toEqual({ paths: ['/music/live'], mode: 'rename', backup: true })
  expect(calls('POST ' + execute)[0].body).toEqual({ plan_id: 'plan7', confirm: true })
})

it('rejects a preview for another target and prevents confirmation', async () => {
  mock('GET ' + jobs + '/p/result', { ...plan, target_id: 8 })
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await screen.findByText('预览目标不匹配')
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})

it('invalidates a preview after changing the operation mode', async () => {
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  await selectOption('执行模式', '只改标签')
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})

async function selectOption(name: string, value: string) {
  fireEvent.click(screen.getByRole('combobox', { name }))
  const option = await screen.findByRole('option', { name: value })
  fireEvent.pointerDown(option, { pointerType: 'mouse' })
  fireEvent.pointerUp(option, { pointerType: 'mouse' })
  fireEvent.click(option)
  await waitFor(() => expect(screen.getByRole('combobox', { name })).toHaveTextContent(value))
}
function treeURL(library_type: string, root: string, path = root) {
  return 'GET /api/local-storage/tree?' + new URLSearchParams({ library_type, root, path })
}

it('browses music from the independent mount, selects a child and resets on a type change', async () => {
  const name = '现场录音-Live recordings '.repeat(5).trim()
  const child = '/music/' + name
  mock(treeURL('music', '/music'), { root_path: '/music', path: '/music', entries: [{ is_dir: true, name, path: child }] })
  mock(treeURL('music', '/music', child), { root_path: '/music', path: child, entries: [] })
  mount()
  fireEvent.click(await button('编辑'))
  fireEvent.click(await button('选择'))
  fireEvent.click(await button(name))
  await waitFor(() => expect(screen.getByRole('button', { name: '使用此目录' })).toBeEnabled())
  fireEvent.click(await button('使用此目录'))
  await screen.findByDisplayValue(child)
  await selectOption('媒体类型', '电视剧')
  await screen.findAllByDisplayValue('/media')
  await selectOption('本地根目录', '/movies')
  mock(treeURL('tv', '/movies'), { root_path: '/movies', path: '/movies', entries: [] })
  fireEvent.click(await button('选择'))
  expect(await button('返回上一级')).toBeDisabled()
  await waitFor(() => expect(screen.getByRole('button', { name: '使用此目录' })).toBeEnabled())
  fireEvent.click(await button('使用此目录'))
  await screen.findAllByDisplayValue('/movies')
  expect(calls(treeURL('tv', '/movies'))).toHaveLength(1)
})

it('isolates late listings after changing roots', async () => {
  const finish = pending(treeURL('music', '/music'))
  mock(treeURL('music', '/media/music'), { root_path: '/media/music', path: '/media/music', entries: [] })
  mount()
  fireEvent.click(await button('编辑'))
  fireEvent.click(await button('选择'))
  await waitFor(() => expect(calls(treeURL('music', '/music'))).toHaveLength(1))
  fireEvent.click(screen.getAllByRole('button', { name: '关闭' }).at(-1)!)
  await selectOption('本地根目录', '/media/music')
  fireEvent.click(await button('选择'))
  await waitFor(() => expect(calls(treeURL('music', '/media/music'))).toHaveLength(1))
  await act(async () => finish({ path: '/music', root_path: '/music', entries: [{ name: 'stale', path: '/music/stale', is_dir: true }] }))
  expect(screen.queryByText('stale')).toBeNull()
  expect(await button('返回上一级')).toBeDisabled()
})

it('preserves an unavailable saved path and requires explicit reselection', async () => {
  const path = '/music/古典/Concertos/Live'
  mock('GET ' + base, [{ ...target, root_path: path }])
  mock('GET /api/local-storage/status', { video_roots: [], music_roots: [{ root: '/music', mounted: false, groups: [] }, { root: '/media/music', mounted: true, readable: true, groups: [] }] })
  mount()
  fireEvent.click(await button('编辑'))
  await screen.findByDisplayValue(path)
  expect(await button('选择')).toBeDisabled()
  expect(await button('保存')).toBeDisabled()
  await selectOption('本地根目录', '/media/music')
  await screen.findAllByDisplayValue('/media/music')
})

it('clears local selections when changing sources and uses the readable legacy music root', async () => {
  mock('GET /api/openlist-connections', [{ id: 9, name: 'Remote', base_path: '/remote', enabled: true }])
  mock('GET /api/local-storage/status', { video_roots: [], music_roots: [
    { root: '/music', mounted: false, groups: [] },
    { root: '/media/music', mounted: true, readable: true, groups: [] },
  ] })
  mount()
  fireEvent.click(await button('编辑'))
  await selectOption('存储来源', 'OpenList')
  expect(screen.queryByRole('combobox', { name: '本地根目录' })).toBeNull()
  await screen.findByDisplayValue('/remote')
  await selectOption('存储来源', '本地目录')
  await screen.findAllByDisplayValue('/media/music')
  expect(screen.queryByDisplayValue('/remote')).toBeNull()
})

it('guides an unscanned target through scan, preview and recovery after an execution error', async () => {
  mock('GET ' + scans, undefined)
  const finish = pending('POST ' + scans)
  mount('/music?target_id=7')
  expect(await screen.findByRole('link', { name: '返回刮削目标' })).toHaveAttribute('href', '/targets')
  fireEvent.click(await button('扫描音乐'))
  expect(await button('扫描音乐…')).toBeDisabled()
  expect(screen.queryByText('生成预览')).toBeNull()
  finish(scan)
  fireEvent.click(await button('生成预览'))
  await screen.findByText('b.mp3')
  routes.set('POST ' + execute, () => Response.json({ code: -1, message: '计划已过期' }, { status: 409 }))
  fireEvent.click(await button('确认执行'))
  await screen.findByText(/计划已过期/)
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(await button('生成预览')).toBeEnabled()
})

it('invalidates a legacy preview on root changes and honors read-only plans', async () => {
  mock('GET /api/music/roots', { roots: ['/music', '/media/music'] })
  mock('POST ' + preview, { ...plan, target_id: undefined })
  mount('/music')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  await selectOption('音乐根目录', '/media/music')
  expect(screen.queryByText('确认执行')).toBeNull()
  mock('POST ' + preview, { ...plan, target_id: undefined, read_only: true })
  fireEvent.click(await button('生成预览'))
  await screen.findByText(/此计划无法执行/)
  expect(calls('POST ' + preview)[1].body).toEqual({ paths: ['/media/music'], mode: 'rename', backup: true })
  expect(screen.queryByText('确认执行')).toBeNull()
})

it('keeps tags-only targets locked and clears confirmation after changing backup policy', async () => {
  mock('GET ' + base + '/7', { ...target, rename_enabled: false })
  mock('GET ' + jobs + '/p/result', { ...plan, mode: 'tags' })
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  expect(screen.getByRole('combobox', { name: '执行模式' })).toHaveTextContent('只改标签')
  fireEvent.click(screen.getByRole('checkbox', { name: '备份原文件' }))
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})

it('discards a loaded plan when the target changes', async () => {
  mock('GET ' + base + '/8', { ...target, id: 8 })
  mock('GET /api/music/roots?target_id=8', { roots: ['/music'] })
  mock('GET ' + base + '/8/music/scans', null)
  const { router } = mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  await act(async () => { await router.navigate('/music?target_id=8') })
  await button('扫描音乐')
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(screen.queryByText('b.mp3')).toBeNull()
})

it('requires nonempty selection, binds a subset and revokes the plan on select all', async () => {
  mock('GET ' + scans, { ...scan, tracks: [...scan.tracks, { id: 2, title: '曲目乙', artist: '歌手乙' }] })
  mount('/music?target_id=7')
  fireEvent.click(await button('取消全选'))
  expect(await button('生成预览')).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', { name: '曲目甲 · 歌手甲' }))
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  expect(calls('POST ' + jobs)[0].body).toMatchObject({ track_ids: [1] })
  fireEvent.click(await button('全选'))
  expect(screen.queryByText('确认执行')).toBeNull()
  await waitFor(() => expect(calls('POST ' + jobs + '/p/cancel')).toHaveLength(1))
})

it('restores a running preview, cancels it and retries without duplicate submission', async () => {
  mock('GET ' + jobs + '/p', { ...job, status: 'running', succeeded: 0 })
  const first = mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('取消任务')
  expect(await button('生成预览')).toBeDisabled()
  first.unmount()
  mount('/music?target_id=7')
  await button('取消任务')
  expect(calls('POST ' + jobs)).toHaveLength(1)
  mock('GET ' + jobs + '/p', { ...job, status: 'cancelled', succeeded: 0 })
  fireEvent.click(await button('取消任务'))
  await button('重试')
  mock('POST ' + jobs, { ...job, id: 'retry' })
  mock('GET ' + jobs + '/retry', { ...job, id: 'retry' })
  mock('GET ' + jobs + '/retry/result', plan)
  fireEvent.click(await button('重试'))
  await button('确认执行')
  expect(calls('POST ' + jobs)).toHaveLength(2)
})

it('keeps the local plan usable during optional matching and ignores late results on mode change', async () => {
  mock('GET ' + jobs + '/p/result', { ...plan, items: [{ ...plan.items[0], candidates: [] }] })
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  const match = { ...job, online: true, id: 'match' }
  mock('POST ' + jobs, match)
  mock('GET ' + jobs + '/match', match)
  const finish = pending('GET ' + jobs + '/match/result')
  fireEvent.click(await button('在线匹配候选'))
  await waitFor(() => expect(calls('GET ' + jobs + '/match/result')).toHaveLength(1))
  expect(calls('POST ' + jobs)[1].body).toMatchObject({ plan_id: plan.id, track_ids: [1] })
  expect(await button('确认执行')).toBeEnabled()
  await selectOption('执行模式', '只改标签')
  await act(async () => finish(plan))
  expect(screen.queryByText(/确认执行|MusicBrainz.*候选/)).toBeNull()
})

it('rejects a result for an unselected track even when the job and plan IDs match', async () => {
  mock('GET ' + jobs + '/p/result', { ...plan, items: [{ ...plan.items[0], track_id: 999 }] })
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await screen.findByText('预览目标不匹配')
  expect(screen.queryByText('确认执行')).toBeNull()
})

it('creates a replacement preview with an opaque candidate key and confirms only the new plan', async () => {
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  const match = { ...job, online: true, id: 'match' }
  mock('POST ' + jobs, match)
  mock('GET ' + jobs + '/match', match)
  const item = { ...plan.items[0], candidates: [{ ...plan.items[0].candidates[0], key: 'opaque', Year: 2021, ArtworkURL: 'https://p2.music.126.net/x/1.jpg' }] }
  mock('GET ' + jobs + '/match/result', { ...plan, items: [item] })
  fireEvent.click(await button('在线匹配候选'))
  const url = 'POST ' + jobs + '/match/select'
  const finish = pending(url)
  const cover = (await screen.findByText(/候选.*2021/)).parentElement!.querySelector('img')!
  expect(cover).toHaveAttribute('referrerpolicy', 'no-referrer')
  fireEvent.error(cover)
  expect(cover).not.toBeVisible()
  fireEvent.click(await button('用此候选预览'))
  await waitFor(() => expect(calls(url)[0]?.body).toEqual({ target_id: 7, scan_id: '11', plan_id: plan.id, choices: { 1: 'opaque' } }))
  expect(await button('确认执行')).toBeDisabled()
  await act(async () => finish({ ...plan, id: 'changed', items: [{ ...item, selected: 'opaque', target: '新曲.mp3', before: { Title: '旧名' }, tags: { Title: '新曲' } }] }))
  await screen.findByText('新曲.mp3')
  expect(calls('POST ' + execute)).toHaveLength(0)
  mock('POST ' + execute, { executed: true, plan_id: 'changed' })
  fireEvent.click(await button('确认执行'))
  await waitFor(() => expect(calls('POST ' + execute)[0]?.body).toMatchObject({ confirm: true, plan_id: 'changed' }))
})

it('retries only failures from the completed matching job', async () => {
  mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('确认执行')
  const failed = { ...job, online: true, id: 'failed', succeeded: 0, failed: 1 }
  mock('POST ' + jobs, failed)
  mock('GET ' + jobs + '/failed', failed)
  mock('GET ' + jobs + '/failed/result', { ...plan, items: [{ ...plan.items[0], match: 'failed', candidates: [] }] })
  fireEvent.click(await button('在线匹配候选'))
  await screen.findByText('查询失败')
  fireEvent.click(await button('只重试失败曲目'))
  await waitFor(() => expect(calls('POST ' + jobs)[2]?.body).toMatchObject({ retry_job: 'failed', plan_id: plan.id }))
})

function liveFixture() {
  const path = jobs + '/live'
  const state = { ...job, live: true, online: true, id: 'live', status: 'running', version: 1, total: 3, failed: 1 }
  const song = { name: '长文件名·Fixture.flac', artist: '甲', state: 'matched', count: 2, track_id: 1, source: 'netease', reason: 'ambiguous' }
  const failure = { name: '乙.mp3', artist: '乙', state: 'failed', count: 0, track_id: 2, source: 'qqmusic', problem: 'HTTP 503' }
  const waiting = { name: '丙.m4a', artist: '丙', state: 'matching', count: 0, track_id: 3, source: 'netease' }
  const candidate = { Title: '候选甲', Artist: '甲', Album: '新专辑', Provider: 'netease', Confidence: .8, Explanation: 'title,artist', key: 'first' }
  const second = { ...candidate, Title: '候选乙', key: 'second' }
  const item = { source: '/music/长路径/Fixture.flac', track_id: 1, tags: { Title: '本地', Artist: '甲', Codec: 'FLAC', Duration: 195, SampleRate: 44100, BitDepth: 16 }, candidates: [candidate, second] }
  const page = { progress: state, revision: 0, rows: [song, failure, waiting], counts: { all: 3, matched: 1, failed: 1, empty: 0, matching: 1, waiting: 0 }, auto: false, automatic: 0, chosen: 0, offset: 0, state: 'all' }
  const route = (filter = 'all') => 'GET ' + path + '/tracks?plan_id=plan7&state=' + filter + '&offset=0&limit=24'
  const ids = [1, 2, 3]
  mock('GET ' + scans, { ...scan, tracks: ids.map(id => ({ id, title: 'Track' + id })) })
  mock('GET ' + jobs + '/p', { ...job, live: true, total: 3, succeeded: 3 })
  mock('GET ' + jobs + '/p/result', { ...plan, items: ids.map(id => ({ track_id: id, source: id + '.flac', target: id + 'b.flac' })) })
  mock('POST ' + jobs, { ...job, live: true, total: 3 })
  mock('GET ' + path, state)
  mock(route(), page)
  mock(route('failed'), { ...page, state: 'failed', rows: [failure] })
  mock('GET ' + path + '/tracks/1?plan_id=plan7', { item, row: song, progress: state })
  mock('GET ' + path + '/tracks/2?plan_id=plan7', { item: { ...item, track_id: 2, candidates: [], match: 'failed' }, row: failure, progress: state })
  return { ids, path, state, page, route, song, item, second }
}

it('edits live matches before completion, restores the draft and confirms the reviewed subset only', async () => {
  const { path, state, page, route, song, item, second } = liveFixture()
  const view = mount('/music?target_id=7')
  fireEvent.click(await button('生成预览'))
  await button('在线匹配候选')
  mock('POST ' + jobs, state)
  fireEvent.click(await button('在线匹配候选'))
  await screen.findByText('44100 Hz')
  expect(calls('POST ' + jobs)[1].body).toMatchObject({ live: true, plan_id: 'plan7' })
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(await button('查看变更预览')).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', { name: '只看变化' }))
  expect(screen.queryByText('碟号')).toBeNull()
  await selectOption('候选版本', '2. 候选乙 · 甲 · 新专辑')
  const picked = { ...song, decision: 'manual', selected: 'second' }
  const next = { ...state, version: 2 }
  const draft = { ...page, revision: 1, chosen: 1, progress: next, rows: [picked, ...page.rows.slice(1)] }
  mock('POST ' + path + '/draft', next)
  mock('GET ' + path, next)
  mock(route(), draft)
  fireEvent.click(await button('选用此候选'))
  await screen.findByText(/#2 · 待确认/)
  expect(calls('POST ' + path + '/draft')[0].body).toEqual({ scan_id: '11', target_id: 7, plan_id: 'plan7', revision: 0, track_id: 1, key: 'second' })
  view.unmount()
  const finished = { ...next, status: 'succeeded', version: 3, succeeded: 2 }
  mock('GET ' + path, finished)
  mock(route(), { ...draft, progress: finished })
  mount('/music?target_id=7')
  await screen.findByText(/#2 · 待确认/)
  expect(calls('POST ' + jobs)).toHaveLength(2)
  expect(calls('GET ' + path + '/result')).toHaveLength(0)
  expect(calls('GET ' + jobs + '/p/result')).toHaveLength(1)
  const reviewed = { ...plan, job_id: 'live', base_plan_id: plan.id, revision: 1, id: 'subset', items: [{ ...item, selected: second.key, before: item.tags, tags: second, target: '/music/renamed.flac' }] }
  mock('POST ' + path + '/review', { ...reviewed, items: [{ ...reviewed.items[0], track_id: 999 }] })
  fireEvent.click(await button('查看变更预览'))
  await screen.findByText('预览目标不匹配')
  expect(screen.queryByText('确认执行')).toBeNull()
  mock('POST ' + path + '/review', reviewed)
  fireEvent.click(await button('查看变更预览'))
  const confirm = await button('确认执行')
  expect(await button('保留本地')).toBeDisabled()
  expect(calls('POST ' + execute)).toHaveLength(0)
  mock('POST ' + execute, { plan_id: 'subset', executed: true })
  fireEvent.click(confirm)
  await waitFor(() => expect(calls('POST ' + execute)[0]?.body).toEqual({ target_id: 7, plan_id: 'subset', confirm: true }))
})

it('filters a live job, retries one failure, enables auto without executing and cancels', async () => {
  const { path, state, ids, page, route } = liveFixture()
  sessionStorage.setItem('music-preview-job', JSON.stringify({ target: 7, scan: '11', mode: 'rename', backup: true, local: 'p', livePlan: 'plan7', online: 'live', ids }))
  mount('/music?target_id=7')
  fireEvent.click(await button('失败 1'))
  await screen.findByText('HTTP 503')
  mock('POST ' + path + '/retry', state)
  fireEvent.click(await button('重试此曲'))
  await waitFor(() => expect(calls('POST ' + path + '/retry')[0]?.body).toMatchObject({ track_id: 2, plan_id: plan.id, revision: 0 }))
  const next = { ...state, version: 2 }
  mock('POST ' + path + '/draft', next)
  mock('GET ' + path, next)
  mock(route('failed'), { ...page, revision: 2, progress: next, rows: [], state: 'failed', auto: true })
  const auto = screen.getByRole('checkbox', { name: '自动选用高置信度结果' })
  expect(auto).not.toBeChecked()
  fireEvent.click(auto)
  await waitFor(() => expect(calls('POST ' + path + '/draft')[0]?.body).toMatchObject({ auto: true }))
  await screen.findByText('此筛选下暂无曲目。')
  mock('POST ' + path + '/cancel', { cancelled: true })
  mock('GET ' + path, { ...next, status: 'cancelled', plan_id: undefined })
  fireEvent.click(await button('取消任务'))
  await button('返回本地预览')
  expect(calls('POST ' + execute)).toHaveLength(0)
  expect(screen.queryByText('确认执行')).toBeNull()
})

it('drops a late live page after changing targets and never restores the old confirmation', async () => {
  const { ids, route, page } = liveFixture()
  sessionStorage.setItem('music-preview-job', JSON.stringify({ target: 7, scan: '11', mode: 'rename', backup: true, local: 'p', livePlan: 'plan7', online: 'live', ids }))
  mock('GET ' + base + '/8', { ...target, id: 8 })
  mock('GET /api/music/roots?target_id=8', { roots: ['/music'] })
  mock('GET ' + base + '/8/music/scans', null)
  const late = pending(route())
  const { router } = mount('/music?target_id=7')
  await waitFor(() => expect(calls(route())).toHaveLength(1))
  await act(async () => { await router.navigate('/music?target_id=8') })
  await button('扫描音乐')
  await act(async () => late(page))
  expect(screen.queryByText('长文件名·Fixture.flac')).toBeNull()
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})
