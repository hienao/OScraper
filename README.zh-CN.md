# OScraper

[English](README.md) · 简体中文

OScraper 是一个面向 OpenList 和本地媒体目录的自托管刮削工作台。它可以按需扫描电影、电视剧和动漫，通过 TMDB 完成匹配，支持逐项预览和批量确认，并在确认后安全地整理媒体文件和写入兼容的元数据。

OScraper 适合希望保留人工确认、操作边界和审计记录的用户。扫描和预览不会修改文件；正式执行遇到目标冲突时会停止，而不是覆盖已有媒体。

## 核心能力

- **支持 OpenList 和本地存储**：可以使用受控的 OpenList 目录，也可以把宿主机目录挂载到 `/media`。
- **支持电影、电视剧和动漫**：解析标题、年份、季集、动漫绝对集数以及 `{tmdbid-N}` 标记。
- **TMDB 辅助匹配**：可以按标题和年份搜索，也可以选择准确的 TMDB ID。
- **执行前完整预览**：查看目录创建、文件重命名、NFO、海报、背景图和分集图片计划。
- **安全写入**：重新检查目录指纹、拒绝过期预览，并且不会覆盖已存在的媒体路径。
- **可恢复作业**：通过持久化的有界 Worker 执行刮削，记录每项操作的检查点并支持失败重试。
- **媒体服务器元数据**：生成兼容 Kodi、Jellyfin 和 Emby 的电影、剧集和分集 NFO XML。
- **完整运行记录**：搜索作业历史、API 日志、应用日志和管理员审计日志，并支持 CSV 导出。
- **易用界面**：响应式明暗主题，支持英文和简体中文。
- **简单自托管**：单个镜像同时支持 `linux/amd64` 和 `linux/arm64`，使用 SQLite 存储。

## 工作流程

```text
连接存储 → 创建受控目标 → 扫描媒体候选
    → 确认 TMDB 匹配 → 检查不可变执行计划
    → 确认执行并监控持久化作业
```

扫描和预览阶段均为只读。可逐项确认计划，也可通过“全部刮削”授权自动提交。

## 使用要求

- 安装了 Docker Compose v2 的 Docker Engine
- TMDB v3 API Key
- 以下至少一种媒体来源：
  - OpenList 账号及能够访问目标媒体目录的 Token；或
  - 可以挂载进容器的宿主机本地目录

使用 OpenList 时，建议创建只允许访问媒体库根目录的专用账号。若需要重命名和写入元数据，Token 必须具备列目录、创建目录、移动、重命名和上传权限。

## 使用 Docker Compose 部署

OScraper 镜像仅发布到 GitHub Container Registry：

```text
ghcr.io/hienao/oscraper
```

下面的示例会自动跟随最新 Beta，适合快速体验。需要受控部署时，请把 `beta` 替换为 GHCR 中的精确版本，以便明确控制升级和回退。

### 1. 准备部署目录

```bash
mkdir -p oscraper/media
cd oscraper
```

创建 `compose.yaml`：

```yaml
services:
  oscraper:
    image: ${OSCRAPER_IMAGE:-ghcr.io/hienao/oscraper:beta}
    container_name: oscraper
    ports:
      - "3113:3113"
    environment:
      APP_ENV: production
      JWT_SECRET: ${JWT_SECRET:?JWT_SECRET is required}
      CREDENTIAL_ENCRYPTION_KEY: ${CREDENTIAL_ENCRYPTION_KEY:?CREDENTIAL_ENCRYPTION_KEY is required}
      TZ: ${TZ:-UTC}
      PUID: ${PUID:-1000}
      PGID: ${PGID:-1000}
      LOCAL_MEDIA_ROOT: ${LOCAL_MEDIA_ROOT:-/media}
      LOCAL_MEDIA_ROOTS: "${LOCAL_MEDIA_ROOTS:-}"
      MUSIC_MEDIA_ROOTS: ${MUSIC_MEDIA_ROOTS:-/media/music,/music}
      UMASK: "${UMASK:-002}"
      SCRAPE_WORKERS: ${SCRAPE_WORKERS:-2}
      SCAN_WORKERS: ${SCAN_WORKERS:-1}
    volumes:
      - oscraper-data:/data
      - oscraper-cache:/cache
      - ${HOST_MEDIA_DIR:-./media}:/media
      - ${MUSIC_HOST_DIR:-./music}:/music
    restart: unless-stopped

volumes:
  oscraper-data:
  oscraper-cache:
```

### 2. 创建环境变量文件

生成两个互相独立的密钥：

```bash
openssl rand -hex 32
openssl rand -base64 32
```

创建 `.env`，把第一个结果写入 `JWT_SECRET`，第二个结果写入 `CREDENTIAL_ENCRYPTION_KEY`：

```dotenv
OSCRAPER_IMAGE=ghcr.io/hienao/oscraper:beta
JWT_SECRET=替换为第一个命令生成的值
CREDENTIAL_ENCRYPTION_KEY=替换为第二个命令生成的值
TZ=Asia/Shanghai

# Linux/NAS 环境请设置为 HOST_MEDIA_DIR 所属用户。
PUID=1000
PGID=1000
UMASK=002

# 暴露给本地刮削目标的宿主机目录，在容器内对应 /media。
HOST_MEDIA_DIR=./media
MUSIC_HOST_DIR=./music

# 可选的有界 Worker 数量，有效范围为 1-4。
SCRAPE_WORKERS=2
SCAN_WORKERS=1
```

请妥善保存并始终保持 `CREDENTIAL_ENCRYPTION_KEY` 不变。该密钥丢失或更换后，已经保存的 OpenList Token 和 TMDB Key 将无法解密。

Linux 和 NAS 用户请在宿主机执行 `id 你的用户名`，把输出的 UID 和主 GID 分别填入 `PUID`、`PGID`。启动进程会初始化 `/data` 和 `/cache`，随后让 Nginx 与 OScraper 使用该非 root 身份运行，并且绝不会修改 `/media` 的所有权。`UMASK=002` 允许所有者和同组用户写入；不需要同组写入时可使用 `022`。

如果 GHCR 包为私有状态，需要先登录：

```bash
echo "$GHCR_TOKEN" | docker login ghcr.io -u YOUR_GITHUB_USERNAME --password-stdin
```

Token 需要具有 `read:packages` 权限。

### 3. 启动 OScraper

```bash
docker compose pull
docker compose up -d
docker compose ps
```

打开 <http://localhost:3113>。健康的部署也会响应以下接口：

```text
http://localhost:3113/api/health/live
http://localhost:3113/api/health/ready
```

首次登录使用一次性账号密码 `admin/admin`。登录后 OScraper 会立即要求更换管理员用户名和密码，完成后才能继续使用。

## 首次配置

1. 打开**设置**，填写 TMDB v3 API Key，选择元数据语言和地区，保存后执行连接测试。
2. 使用 OpenList 时，打开**连接**，填写服务地址和 Token，设置账号根目录并验证连接。
3. 打开**刮削目标**，创建电影、电视剧或动漫目标：
   - 选择 OpenList 连接及其允许根目录下的目录；或
   - 选择**本地目录**、媒体类型和本地根目录。可以直接使用该根或浏览并选择子目录。
4. 只有希望 OScraper 整理现有目录和文件名时才启用媒体重命名。关闭重命名后仍然可以生成元数据。
5. 执行扫描，检查识别出的媒体候选，必要时修正 TMDB 匹配，并查看完整预览。
6. 确认每项重命名和生成文件都正确后再执行，并在**作业**页面监控进度。

第一次处理真实媒体时，请使用媒体库中可恢复的小型副本，不要直接从主媒体库开始。

### 本地多版本电影

以本地目标 `/media/电影` 为例，把《惊天魔盗团》的不同版本直接放在 `惊天魔盗团 (2013)` 子目录中。先扫描，再打开 TMDB 预览。**电影版本**会显示每个正片的实际尺寸、可用的动态范围、视频编码、音频编码和语言、时长。两个不同清晰度的版本可自动标为 `2160p` 和 `1080p`。同为 1080p 时，若动态范围不同，可得到 `1080p HDR10` 和 `1080p SDR`。已标明的剪辑版会保留，时长仅用于区分版本。

可修改标签并点击**应用标签**重新预览。重复或缺失的标签会阻止执行。开启**允许媒体重命名**并确认执行后，视频才会按 `标准电影名 - 版本标签.ext` 重命名，关联字幕和外部音轨跟随。批量确认后使用相同规则，跳过冲突项。扫描和预览不改动媒体文件。

镜像自带 ffprobe。直接运行后端时，请将支持 `fd` 协议的 ffprobe 放入 PATH。仅预览本地 2–8 个正片时探测，失败的文件回退到文件名识别。OpenList 和单版本不调用 ffprobe。

### 全部刮削

确认前请核对扫描编号和媒体数量。即使其他标签页重新扫描，批次仍使用确认时的扫描结果。默认排除已刮削媒体，可勾选重新刮削。已有 TMDB ID 或搜索结果唯一且计划可执行时，系统会自动提交作业，包括已启用的重命名操作，无需逐项确认。多个匹配或计划冲突会跳过。

刷新页面或关闭弹窗后，在原目标点击**扫描媒体**即可查看排队中或运行中的批次。没有活动批次时会启动新扫描。点击**停止**将跳过剩余媒体，已提交的作业仍会在**作业**页继续执行。连续触发 TMDB 限流时，系统会自动中止批次，将剩余媒体标为因限流跳过。作业完成后请重新扫描以刷新媒体状态。

## 存储与权限

| 挂载点 | 用途 | 持久化要求 |
| --- | --- | --- |
| `/data` | SQLite 数据库、迁移记录和持久化作业工作区 | 必须持久化，示例使用 `oscraper-data` |
| `/cache` | API/应用日志及临时缓存 | 建议持久化，示例使用 `oscraper-cache` |
| `/media` | 暴露给本地刮削目标的宿主机媒体 | 仅本地目标需要 |

容器启动时仅使用必要的 root 权限初始化 `/data` 和 `/cache`，随后让 Nginx 与 OScraper 使用配置的非 root `PUID:PGID` 运行。扫描要求该身份原本就能读取 `HOST_MEDIA_DIR`，重命名或写入元数据还要求可写；OScraper 不会修改媒体库所有权。本地目标中的符号链接会被主动忽略或拒绝。

OScraper 仅支持单实例运行。应用使用 SQLite 和本地作业检查点，请勿让多个运行中的容器同时挂载同一个 `/data` 卷。

## 升级

在 [GHCR 镜像包](https://github.com/hienao/OScraper/pkgs/container/oscraper)中查看可用标签，备份持久化数据卷，然后把 `OSCRAPER_IMAGE` 修改为需要的精确版本并运行：

```bash
docker compose pull
docker compose up -d
docker compose ps
```

`beta` 标签会在每次拉取时跟随最新 Beta。正式版也会发布 `latest`，但受控环境和生产部署仍建议固定精确版本。

## 故障排查

查看容器日志：

```bash
docker compose logs --tail=200 oscraper
```

常见检查项：

- **容器无法启动**：确认 `JWT_SECRET` 不少于 32 个字符，`CREDENTIAL_ENCRYPTION_KEY` 是原始 32 字节值或 32 字节值的 Base64 编码。
- **本地媒体不可用**：执行 `id 你的用户名`，设置匹配的 `PUID`/`PGID`，并检查 `HOST_MEDIA_DIR` 和 Docker 文件共享配置。
- **OpenList 测试失败**：检查服务地址、Token、账号根目录和所需权限。
- **TMDB 测试失败**：检查 API Key、元数据地区/语言、代理和出站网络。
- **预览已过期**：扫描后源目录发生了变化，需要重新扫描并生成预览。
- **作业报告目标冲突**：人工检查已经存在的目标并重新生成计划，OScraper 不会覆盖目标。
- **作业被中断**：检查当前存储状态，然后在**作业**页面从保存的检查点重试。

备份恢复、权限配置、灰度验证和故障处理详见[运维指南](docs/operations.md)。

## 当前限制

- 当前版本为按需刮削，不包含定时扫描。
- OScraper 用于整理已有媒体和写入元数据，不生成 STRM 文件。
- 作业完成后不会自动刷新 Kodi、Jellyfin 或 Emby 媒体库。
- 本地目标不能跟随符号链接，也不能跨文件系统移动媒体。
- 不支持多个实例共享同一个数据库。

## 相关文档

- [运维与恢复](docs/operations.md)
- [发布渠道和镜像标签](docs/release.md)
- [架构与设计](docs/design.md)

## 许可证

版权所有 © 2026 hienao。

OScraper 的原创源代码和文档采用 [知识共享 署名—禁止演绎 4.0 国际许可证](LICENSE)（`CC-BY-ND-4.0`）。在保留署名的前提下，允许复制和重新分发未经修改的原始内容，包括商业用途；禁止分发经过修改、改编或二次开发的版本。第三方组件仍遵循各自的许可证。

### 本地多根目录

电影、电视剧和动画沿用 `LOCAL_MEDIA_ROOT`（默认 `/media`）。非空的 `LOCAL_MEDIA_ROOTS` 会替代单根配置，首项是默认根。例如先在 Compose 的 volumes 中添加 `- /srv/films:/films:ro`，再设置 `LOCAL_MEDIA_ROOTS=/media,/films`。保留旧目标所在的根。音乐独立使用 `MUSIC_MEDIA_ROOTS`，新建优先选择可读的 `/music`，否则选择列表中首个可读根。仅使用旧目录时可设为 `/media/music`。

列表使用逗号分隔的容器内绝对路径。共享目录需在两份列表中显式授权。不要授权系统目录。应用拒绝 `/`、路径穿越与符号链接。只读挂载可扫描，写入仍需宿主机权限与操作确认。编辑保留原路径，挂载失效时请恢复挂载或手动改选。已启用的目标不能重叠。

### 音乐根目录与安全限制

音乐扫描使用逗号分隔的 `MUSIC_MEDIA_ROOTS`，默认值为 `/media/music,/music`。Compose 将 `MUSIC_HOST_DIR` 挂载到 `/music`，设置宿主机音乐目录后可通过 `GET /api/music/roots` 获取允许根。根外路径、远程 URL 和符号链接逃逸会返回 `music.path_not_allowed` 或 `music.remote_read_only`。MP3、FLAC、M4A 标签写入和重命名必须位于允许根且容器用户可写，执行前会再次校验预览路径。

### 音乐目标

在刮削目标中选择本地目录和音乐（`library_type=music`），选择本地根目录或其子目录。点击“扫描音乐”，然后打开音乐处理页面，检查预览并确认执行。重命名需先在目标上启用。MP3、FLAC、M4A 支持标签写入，OGG、Opus、WAV 仅支持扫描和重命名。OpenList 音乐目标只读，暂不支持远程音乐扫描。

用 `POST /api/scrape-targets/:id/music/scans` 扫描，同一路径的 GET 返回最近快照。默认全选，包括首批展示的 50 首之外的曲目。可先取消全选再逐首勾选。本地预览与确认执行仅包含已选曲目，默认开启备份。本地预览不访问外部来源。

本地预览不联网。点击“在线匹配候选”后，默认按 **网易云音乐 → QQ 音乐 → iTunes Search（中国区）→ MusicBrainz** 搜索，保留已保存的顺序和开关。在“设置 → 音乐元数据来源”中可测试、排序或停用。内置源无需登录或密钥，可选用[自定义 HTTPS 网关](docs/operations.md#music-metadata-sources)替代网易云或 QQ。匿名访问受网络和版权范围影响，QQ 可能拒绝跨域请求。无结果、报错、超时或限流会自动回退，取得有效候选即停止。

查询会将已选曲名、艺术家及专辑（可能来自文件名）发送给实际尝试的来源，网易云按需用歌曲 ID 补充详情。浏览器从外部图片服务加载封面，仅供展示。不会请求音频或歌词。可只重试失败曲目。默认保留本地标签。请核对艺术家、专辑、发行年份和路径，留意翻唱与现场版本，再确认执行。

匹配中即可按状态筛选，逐曲切换候选版本、对比八项标签、选用或保留本地。候选缺失字段保留原值。可重试单首失败曲目或全部失败项。**自动选用高置信度结果**默认关闭，仅接受唯一候选、歌名歌手一致、时长可信且差值同时不超过 2 秒和 1%、无版本冲突的结果。关闭可撤销自动选用，手选不受影响。匹配结束后点**查看变更预览**，服务端只为已选用的曲目生成新计划，明确确认后才执行。详见[实时匹配说明](docs/operations.md#live-matching)。

目标处理使用[后台预览任务](docs/operations.md#music-preview-jobs)，同一标签页刷新可恢复。文件变动、服务重启或扫描满 24 小时后请重新扫描。旧版 `/music` 路径入口和同步 `/api/music/preview` 接口仍支持授权根内的路径，可能遍历整个目录。
