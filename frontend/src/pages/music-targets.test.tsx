import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router-dom'
import { i18n } from '@/i18n'
import { removeAccessToken, writeAccessToken } from '@/lib/auth-token'
import { TargetsPage } from './targets-page'
import { MusicPage } from './music-page'

const target = { id: 7, name: '唱片库', library_type: 'music', root_path: '/music', source_type: 'local', enabled: true, rename_enabled: true }
const scan = { id: '11', target_id: 7, status: 'succeeded', tracks: [{ id: 1, title: '曲目甲', artist: '歌手甲' }] }
const plan = { id: 'plan7', target_id: 7, read_only: false, items: [{ source: 'a.mp3', target: 'b.mp3', candidates: [{ Title: '候选', Artist: '歌手甲', Confidence: 92 }] }] }
const base = '/api/scrape-targets'
const scans = `${base}/7/music/scans`
const preview = '/api/music/preview'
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
  routes.clear()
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
  mock('GET /api/local-storage/status', { root: '/media', mounted: true, readable: true, writable: true, groups: [] })
  mock('GET ' + scans, scan)
  mock('GET /api/music/roots?target_id=7', { roots: ['/music'] })
  mock('POST ' + preview, plan)
  mock('POST ' + execute, { executed: true })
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
  fireEvent.click(screen.getByRole('combobox', { name: '媒体类型' }))
  const option = await screen.findByRole('option', { name: '音乐' })
  fireEvent.pointerDown(option, { pointerType: 'mouse' })
  fireEvent.pointerUp(option, { pointerType: 'mouse' })
  fireEvent.click(option)
  await waitFor(() => expect(screen.getByRole('combobox', { name: '媒体类型' })).toHaveTextContent('音乐'))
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
  await screen.findByText(/succeeded · 1 首/)
  view.unmount()
  mock('GET ' + scans, scan)
  mount()
  await screen.findByText(/succeeded · 1 首/)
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
  const { router } = mount()
  fireEvent.click(await button('打开音乐处理'))
  await screen.findByText('曲目甲 · 歌手甲')
  expect(calls('GET /api/music/roots?target_id=7')).toHaveLength(1)
  expect(router.state.location.search).toBe('?target_id=7')
  expect(screen.queryByLabelText('本地目录')).toBeNull()
  fireEvent.change(screen.getByLabelText('执行模式'), { target: { value: 'tags' } })
  fireEvent.click(await button('扫描并生成预览'))
  await screen.findByText('候选 · 歌手甲 · 置信度 92')
  expect(calls('POST ' + scans)).toHaveLength(0)
  expect(calls('POST ' + preview)[0].body).toEqual({ target_id: 7, mode: 'tags' })
  expect(calls('POST ' + execute)).toHaveLength(0)
  fireEvent.click(await button('确认执行'))
  await screen.findByText('执行完成')
  expect(calls('POST ' + execute).map(r => r.body)).toEqual([{ target_id: 7, plan_id: 'plan7', confirm: true }])
  expect(requests.every(r => r.auth === 'Bearer test')).toBe(true)
  expect(screen.queryByText('确认执行')).toBeNull()
})

it('discards the old plan and ignores late scan data when switching targets', async () => {
  const finish = pending('GET ' + scans)
  mock('GET /api/music/roots?target_id=8', { roots: ['/music'] })
  mock('GET ' + base + '/8', { ...target, id: 8 })
  mock('GET ' + base + '/8/music/scans', { ...scan, target_id: 8, tracks: [{ id: 2, title: '曲目乙', artist: '歌手乙' }] })
  const { router, client } = mount('/music?target_id=7')
  fireEvent.click(await button('扫描并生成预览'))
  await button('确认执行')
  await waitFor(() => expect(calls('GET ' + scans)).toHaveLength(1))
  await act(async () => { await router.navigate('/music?target_id=8') })
  await screen.findByText('曲目乙 · 歌手乙')
  finish(scan)
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(screen.getByText('曲目乙 · 歌手乙')).toBeVisible()
  expect(screen.queryByText(/曲目甲|确认执行|候选/)).toBeNull()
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
  fireEvent.change(await screen.findByDisplayValue('/music'), { target: { value: '/music/live' } })
  fireEvent.click(await button('扫描并生成预览'))
  fireEvent.click(await button('确认执行'))
  await screen.findByText('执行完成')
  expect(calls('POST ' + preview)[0].body).toEqual({ paths: ['/music/live'], mode: 'rename' })
  expect(calls('POST ' + execute)[0].body).toEqual({ plan_id: 'plan7', confirm: true })
})

it('rejects a preview for another target and prevents confirmation', async () => {
  mock('POST ' + preview, { ...plan, target_id: 8 })
  mount('/music?target_id=7')
  fireEvent.click(await button('扫描并生成预览'))
  await screen.findByText('预览目标不匹配')
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})

it('invalidates a preview after changing the operation mode', async () => {
  mount('/music?target_id=7')
  fireEvent.click(await button('扫描并生成预览'))
  await button('确认执行')
  fireEvent.change(screen.getByLabelText('执行模式'), { target: { value: 'tags' } })
  expect(screen.queryByText('确认执行')).toBeNull()
  expect(calls('POST ' + execute)).toHaveLength(0)
})
