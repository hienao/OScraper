# OScraper 运维与灰度指南

## 1. 上线前准备

从旧名称升级时，默认 SQLite 文件 `openlist-scraper.db` 和浏览器存储键仍保留原值作为兼容标识，请勿仅因应用更名而手工改名或删除。

1. 从 `.env.example` 复制 `.env`，生成独立的 `JWT_SECRET` 与 32 字节 `CREDENTIAL_ENCRYPTION_KEY`。加密密钥一旦更换，已有 OpenList Token 和 TMDB Key 将无法解密。
2. 应用仅支持 SQLite 和单实例部署；不要让多个应用容器同时挂载或访问同一个 SQLite 文件。
3. `/data` 保存业务数据库和作业工作区，`/cache` 保存 API/应用日志。日志页配置的保留期会同时清理 API、应用和审计日志；审计日志位于业务数据库。
4. OpenList Token 至少需要目标目录的读取、创建目录、移动、重命名和上传权限。建议使用只覆盖媒体库根目录的专用账号。
5. Linux/NAS 部署请执行 `id 运行用户`，将 UID 和主 GID 配置为 `PUID`、`PGID`。若媒体目录由另一个组授权，再将该组 ID 配置为 `MEDIA_GID`。容器只会自动初始化 `/data`、`/cache` 的所有权，不会修改 `/media`。
6. 本地刮削通过 `HOST_MEDIA_DIR` 挂载到容器 `/media`；扫描需要运行 UID 及其主组/附加组具备读取权限，重命名和元数据写入还需要写入权限。本地目标不跟随符号链接。

关键参数：

| 参数 | 默认值 | 说明 |
| --- | ---: | --- |
| `PUID` | 1000 | Nginx 与 OScraper 的运行用户 ID，必须大于 0 |
| `PGID` | 1000 | Nginx 与 OScraper 的运行组 ID，必须大于 0 |
| `MEDIA_GID` | 空 | 可选的媒体目录附加组 ID；媒体目录所属组与 `PGID` 不同时使用 |
| `UMASK` | 002 | 新建文件和目录的权限掩码，可使用三位或四位八进制格式 |
| `SCRAPE_WORKERS` | 2 | 并发 Worker，允许 1–4；同一 OpenList 连接的写操作仍串行 |
| `SCRAPE_QUEUE_SIZE` | 100 | 等待与运行作业的有界容量 |
| `SCAN_WORKERS` | 1 | 目录扫描并发数，允许 1–4；与写作业 Worker 隔离 |
| `SCAN_QUEUE_SIZE` | 20 | 等待与运行扫描的有界容量 |
| `MAX_IMAGE_BYTES` | 20971520 | 单张图片上限，允许 1–100 MiB |
| `JOB_RETENTION_DAYS` | 7 | 首次运行时作业记录及遗留作业工作区的默认保留天数，允许 1–30；之后可在作业页修改记录保留期（不影响工作区保留期） |
| `LOG_RETENTION_DAYS` | 7 | 首次运行时 API、应用和审计日志的默认保留天数，允许 1–30；之后可在日志页修改 |
| `DATA_RETENTION_DAYS` | 30 | 无引用候选项及扫描记录保留天数；预览仍按自身过期时间清理 |

本地目录示例：

```env
HOST_MEDIA_DIR=/mnt/nas/media
PUID=1026
PGID=100
MEDIA_GID=101
UMASK=002
```

上面的 UID/GID 仅为示例，请以宿主机 `id 运行用户` 的输出为准。容器内会看到 `/media/movies`、`/media/tv` 等子目录。不同本地刮削目标不能使用互相包含的根目录；本地写作业全局串行，且不支持跨文件系统移动。

## 2. 备份与恢复

执行备份前停止应用，避免复制到不一致的 SQLite/WAL 状态：

```bash
docker compose stop app
tar -czf oscraper-backup-$(date +%Y%m%d-%H%M%S).tar.gz runtime/data .env
docker compose start app
```

恢复时停止应用，把备份中的 `runtime/data` 和原始 `.env`（尤其是加密密钥）恢复到同一路径，再启动应用。不要只恢复数据库而丢弃失败作业仍引用的 `/data/work/jobs`。

恢复后先访问 `/api/health/ready`（就绪）和 `/api/health/live`（存活），再检查作业列表中是否有 `job.interrupted`，这些作业应由管理员确认后从检查点重试。健康报告同时包含 Job/扫描队列、日志丢弃计数、数据清理状态和本地挂载状态。

## 3. 升级与回退

1. 备份业务数据和密钥。
2. 拉取或构建新镜像，先运行 `docker compose config` 检查配置。
3. `docker compose up -d --build app`；启动时会按 `schema_migrations` 自动应用版本化迁移。
4. 检查健康接口、登录、连接测试、日志页和作业页。
5. 如果升级后需要回退，停止新版本，恢复升级前的数据备份和旧镜像。不要用旧二进制直接打开已经升级且未恢复的数据库。

## 4. 真实 OpenList 小规模灰度

请使用可恢复的测试副本或单独的小型媒体目录，不要第一次就在主媒体库执行。

- 电影：放入一个视频、一个同名字幕；再加入同标题年份的 2160p/1080p 两个版本，确认扫描后只形成一个电影候选，版本标签可编辑，字幕跟随对应版本，目标使用 `电影名 - 版本` 且只生成一个 `movie.nfo`。
- 电视剧：放入两集和一个字幕；确认 `Season 01`、`S01E01/S01E02`、show NFO、分集 NFO 与缩略图路径。
- 冲突保护：预览完成后手工创建一个目标同名文件，提交应被阻断或执行应以 `job.target_exists` 停止，现有文件不得改变。
- 断点恢复：在元数据上传阶段停止容器；重启后作业应显示 `job.interrupted`，点击重试后只继续未完成操作。
- 幂等：使用相同 `Idempotency-Key` 重复提交同一预览，应返回同一作业。
- 权限与脱敏：用权限不足 Token 验证错误可见但 Token 不出现在 API、应用或审计日志；普通未认证请求必须返回 401。
- 兼容性：在 Kodi/Jellyfin/Emby 中刷新该测试库，确认电影、剧集标题、简介、季集号和图片可读取。

灰度完成后从页面导出三类日志保存验收记录。任何路径或 TMDB 匹配不符合预期时停止扩大范围，重新扫描并生成新预览；不要复用过期或指纹不一致的预览。

## 5. 故障处理

- `preview.stale`：OpenList 目录在扫描/预览后变化，重新扫描。
- `job.target_exists`：目标路径已被占用；人工检查后重新规划，应用不会覆盖媒体。
- `job.interrupted`：进程退出导致；确认 OpenList 当前状态后从作业页重试。
- 全部刮削：通过 `GET /api/scrape-targets/:id/batches/active` 查询目标的排队中或运行中批次，无活动批次时 `data` 为 `null`。创建批次时传入确认的 `scan_id`。刷新后在同一目标点击“扫描媒体”可恢复进度并停止。停止仅跳过尚未提交的媒体，已提交作业继续执行。
- `batch.rate_limited`：连续 5 项重试后仍被 TMDB 限流，批次失败，剩余项以 `rate_limited` 计入跳过。手动停止的批次和对应跳过原因均为 `canceled`。待限流解除且已提交作业执行完毕后重新扫描。
- `job.queue_full`：等待现有作业结束，或在评估 OpenList 限流后提高队列；提高 Worker 不会绕过单连接串行保护。
- `scan.queue_full`：等待现有目录扫描结束，或调整独立的 `SCAN_QUEUE_SIZE`；扫描任务已持久化，进程重启后会继续处理未完成任务。
- `job.invalid_image_type` / `job.image_too_large`：检查 TMDB 图片代理响应和 `MAX_IMAGE_BYTES`。
- SQLite `busy/locked`：确认只有一个应用实例访问文件，并确认挂载存储支持文件锁；本应用不支持多实例共享数据库。
- `local.not_mounted` / `local.permission_denied`：检查 `HOST_MEDIA_DIR` 是否正确挂载，并确认状态接口展示的 UID/组与宿主机目录权限匹配。通常设置 `PUID`/`PGID` 即可；媒体目录使用其他共享组时设置 `MEDIA_GID`。容器不会自动修改 `/media` 权限。
- `local.cross_device_move`：源和目标落在不同文件系统；首版不会自动复制后删除，请调整挂载或目标目录。

应用收到 SIGTERM 后会停止接收新 HTTP 请求并等待作业退出，最长 10 秒。尚未安全结束的作业会在下次启动时标记为可重试。

### 音乐目录

`MUSIC_MEDIA_ROOTS` 默认是 `/media/music,/music`。Compose 中设置 `MUSIC_HOST_DIR=/srv/music` 可使用独立挂载 `/music`，再调用 `GET /api/music/roots` 获取允许根。`music.path_not_allowed` 表示根外路径或符号链接逃逸，`music.remote_read_only` 表示 OpenList/HTTP 远程路径不可写。MP3、FLAC、M4A 标签、备份和重命名都必须位于允许根且可写，预览建立和执行时都会校验。

## Music target operations

Configure `MUSIC_MEDIA_ROOTS` before creating a local music target. Target-scoped requests derive the root from `target_id`, scan into `music_tracks`, and require a preview confirmation before writing tags or renaming files. OpenList music targets are intentionally read-only. Legacy `/api/music/*` requests remain supported and are checked by the roots guard.

The scanner currently handles local music only. In Compose, set `MUSIC_HOST_DIR` to the host library and use `/music` inside the container. Back up the SQLite database before migration 6 and restore that backup if rolling back. The migration keeps unlinked legacy tracks with a null target ID. Rescan after a restart or rename to refresh the displayed snapshot. File operations across multiple tracks are not transactional. Back up the library before confirming writes.

### Music preview jobs

在同一服务进程内，扫描、预览和候选任务共用最近的目标快照。扫描仍是同步操作。页面默认勾选全部曲目，包含尚未展开的行。可取消全选再勾选部分曲目。生成预览时不遍历目录、不联网。主动在线匹配默认优先网易云，失败后依次尝试 QQ 音乐、iTunes 中国区和 MusicBrainz，可取消或重试。默认保留本地标签，选用候选、重新预览并确认后才会应用。刷新同一浏览器标签页可恢复已提交的任务，需允许会话存储。新增文件不会进入旧快照。曲目变动、扫描过期或服务重启后请重扫。多文件执行可能部分成功，报错后先检查原文件和备份。

1. Scan the local target at `POST /api/scrape-targets/:id/music/scans` or read the latest scan with GET. Use the returned scan ID and track IDs. Submission example for `POST /api/music/preview-jobs` follows.

   ```json
   {"target_id":7,"scan_id":"123","track_ids":[31,42],"mode":"rename","backup":true}
   ```

2. Expect HTTP 202 and `data.id`. Empty, duplicate and foreign track IDs are rejected. Poll `GET /api/music/preview-jobs/:job` for status, total, succeeded, failed and error. On `succeeded`, fetch `GET /api/music/preview-jobs/:job/result` once. Check the target, scan, track IDs, mode, backups and destinations. The result ID is the plan ID. A repeated running request returns the same task. A new local preview replaces the previous one for that target.
3. Optionally repeat step 1's preview request with the same fields and the extra `plan_id` from step 2. This creates a separate online task. It sends title, artist and album to enabled sources in priority order, stopping at the first usable candidate list. Check failure counts and per-track warnings even on completion. Failed providers leave the local preview usable. Successful queries cache up to 20 candidates for ten minutes across at most 512 keys per process. Concurrent identical requests share a lookup. Four online jobs can run at once. Each lookup allows five seconds for HTTP and fifteen seconds including queueing.
4. Use `POST /api/music/preview-jobs/:job/cancel` to stop work. Cancelling a local task revokes its plan and online task. Cancelling only matching preserves the local plan. Retry by submitting again. Changing selection, mode, backup or target in the page discards the prior preview. Rescanning revokes the prior snapshot. Jobs and plans expire 24 hours from scan start or on process restart. Keep requests on the same instance.
5. After explicit review send `POST /api/music/execute` with `target_id`, the local `plan_id` and `confirm: true`. The plan is single-use. Backup defaults to true. A changed file identity, size, mtime or CUE presence requires a fresh scan. This check does not hash audio content. Changes on disk during execution can still interrupt a batch.

The synchronous compatibility endpoint `POST /api/music/preview` accepts a whole target or legacy paths. It may walk directories and no longer queries providers. For a 504, check the actual request path and proxy logs. The initial scan, legacy preview, full result download and execution can still take time. Increasing proxy timeouts is unnecessary for job polling.

### Live matching

For a target preview whose status advertises `live: true`, the web app adds `"live":true` to the **online** request in step 3. The original scope stays fixed. The local plan cannot be executed while the live task is active. Cancelling matching discards the draft and its review, then allows the user to return to the local plan. Existing clients can omit the flag to keep the earlier workflow.

All paths below are relative to `/api/music/preview-jobs/:job` for the online job.

- Poll the status and refresh the visible page when `version` advances. Use `GET /tracks?plan_id=…&state=all&offset=0&limit=24` (maximum 100) for rows, counts, decisions and draft revision. Filters are `all`, `matched` (including successful fallback), `empty` (including skipped lookups when all sources are disabled), `failed` (including incomplete searches), `matching` and `waiting`. The list reflects the current queue. Rows can move between filters.
- Use `GET /tracks/:track?plan_id=…` for one track's candidates, local tags and audio properties. Neither GET searches a provider. An authorized, seekable file descriptor is passed to FFprobe with file and network protocols disabled. Details and eligibility checks share one probe per scan entry. The scanner never launches FFprobe. Unavailable values display as a dash. Lossy files may have no bit depth.
- Each POST includes `target_id`, `scan_id`, the original local `plan_id` and current `revision`. A stale edit returns 409. With `POST /draft` add `track_id` and that track's opaque `key` (empty to keep local), or send `auto: true` or `auto: false` as a separate edit. Manual choices override automatic ones. The draft lives in server memory. Refreshing the same tab restores the job and decisions, and the user can request a fresh review.
- `POST /retry` queues all current failures or just one failed `track_id`. Successful results, keys and choices stay in place. During matching, retries join the queue with the same providers. A retry after completion reloads settings.
- Once the job succeeds, `POST /review` creates an immutable single-use plan for the adopted subset. It returns the job ID, base plan ID and revision. Changing the draft, retrying, cancelling or generating another review invalidates the prior review. Check each path and field. Use step 5 with the **new review ID**. Only confirmation can write. Backup remains enabled by default. Rename-only uses the candidate to build the path without writing tags.

Automatic selection starts **off** for each job. It requires exactly one valid result from the first successful source with no earlier source error, a source ID, matching embedded title and artist (Unicode NFC, case folding to lowercase and collapsed whitespace), and compatible album and album artist when both sides supply them. Both durations must be 30–1800 seconds, differ by at most 2 seconds **and** by at most 1% of local duration. An FFprobe warning, unavailable descriptor support, CUE, missing evidence, ambiguous release or version indicators such as live, cover, remix or remaster require manual review. Custom gateway results have no trusted duration. The displayed metadata score is independent of this decision. Catalog coverage and version detection are limited, so review all proposed changes. A missing value retains the local field. Cover images are for preview only.

### Music metadata sources

Only authenticated administrators who have completed setup can manage music. The Settings page reads and saves the complete ordered list with GET/PUT `/api/music/providers`. Only names and enabled flags persist in SQLite (`music.providers.v1`). Without a saved setting, all four sources are enabled in this order — NetEase Cloud Music, QQ Music, iTunes CN, MusicBrainz. Saved order and switches are preserved. Sources missing from an existing list are appended disabled. Local preview never invokes a provider. Settings changes apply to new jobs. Cancel existing jobs before withdrawing permission. The Test action uses POST `/api/music/providers/:name/test`, even for a disabled but configured source. It bypasses cached results and sends only a fixed Beethoven / Fur Elise query. A valid empty list indicates a working search endpoint. Tests do not request details or covers. A successful test cannot guarantee catalog coverage.

- [MusicBrainz recording search](https://musicbrainz.org/doc/MusicBrainz_API/Search) uses JSON, a project contact User-Agent and at most one start per second. Check [service plans](https://musicbrainz.org/doc/MusicBrainz_API/FAQ) for commercial use and [rate limits](https://musicbrainz.org/doc/MusicBrainz_API/Rate_Limiting) for shared IPs.
- [iTunes Search](https://performance-partners.apple.com/search-api) requests up to five songs from the CN storefront at intervals of at least 3.1 seconds. Check Apple's terms before enabling. The adapter ignores promotional clips.
- NetEase uses anonymous HTTPS GET on `music.163.com/api/search/get/web`. Up to five unique song IDs are sent together to `/api/song/detail` when the search lacks a year, cover, artist or album. This optional step has a three-second budget and separate cache and backoff. Search hits survive detail errors.
- QQ uses anonymous HTTPS GET on `c.y.qq.com/soso/fcgi-bin/client_search_cp`. Require success codes and a structured `data.song.list`. HTTP 200 may still indicate a cross-origin denial. Neither service needs login, cookies, keys or signatures. Both can change or deny access. Each built-in Chinese search and detail endpoint starts at most one request per second per process. Disable unavailable services or use an authorized gateway.

Matching sends selected titles, artists and albums, which can come from filenames. Only use services you are authorized to query. Browsers may contact external cover hosts (NetEase, QQ, Apple or Cover Art Archive) without a Referer. Images are display-only and failures do not affect selection. No audio or lyric requests are made.

Leave gateway variables empty for built-ins. Each URL replaces the corresponding built-in. Invalid overrides disable that source. Tokens are ignored without a valid custom URL and never sent to built-ins. Use separate server-side HTTPS URLs, without credentials, query or fragment. Redirects are rejected. Example server environment (replace placeholders, restart the backend, then test and enable the sources):

```dotenv
MUSIC_NETEASE_URL=https://metadata.example.org/netease/search
MUSIC_NETEASE_TOKEN=
MUSIC_QQMUSIC_URL=https://metadata.example.org/qq/search
MUSIC_QQMUSIC_TOKEN=
```

Each gateway receives GET with URL-encoded `title`, `artist`, `album` and optional `Authorization: Bearer <token>`. Keep secrets outside source control. Restrict server egress to trusted destinations and redact query strings and authorization headers in proxy logs. Submitted URLs and tokens are ignored. Return HTTP 200 with at most 1 MiB of JSON. Use string IDs, an empty array for no hits and non-2xx for upstream failures. Example response:

```json
{"results":[{"id":"123","title":"曲名","artist":"歌手","album":"专辑","year":2021}]}
```

Search and tests share per-source throttling in one process (300 ms minimum for each gateway). A 429 or 503 records a cooldown and allows immediate fallback. Check `reason` and `resume_at` for load shedding such as `search-shed` or `global`. Respect Retry-After seconds or HTTP date. Consecutive failures defer the next request by 1 then 2 seconds plus under 250 ms jitter. From the third failure, pause for at least one minute. A longer Retry-After wins. There is no busy retry loop. On recovery, retry failed tracks. Coordinate quotas separately across multiple instances.

For compatibility jobs without the live flag, track states are `unattempted` (no enabled source), `empty` (no hits), `matched`, `partial` (fallback succeeded), `incomplete` (errors plus empty responses) and `failed`. Add `retry_job` with the completed online job ID to the same online request to search only failed and incomplete tracks. Successful results and their keys remain available. The browser remembers job IDs and selection in session storage for refresh recovery.

POST `/api/music/preview-jobs/:job/select` against the completed online job, for example:

```json
{"target_id":7,"scan_id":"123","plan_id":"current-plan-id","choices":{"31":"candidate-key","42":""}}
```

Use the candidate's opaque `key` from that track, never an external ID. Empty restores scan tags. Omitted tracks retain previous choices. The server rechecks the files and replaces the plan ID. Only nonempty title, artist, album and a valid release year can come from the candidate. Missing fields retain local values. Scores compare trimmed case-insensitive title (50%), artist (30%) and album (20%). Check the new preview before confirming its new ID. Rename-only uses the chosen fields for the path alone. M4A needs a standard moov/udta/meta/ilst structure. A fast-start file may have its metadata moved to the end to preserve media offsets. Keep backups enabled.
