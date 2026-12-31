# OScraper

English · [简体中文](README.zh-CN.md)

OScraper is a self-hosted media scraping workspace for OpenList and local media directories. It scans movies, TV shows, and anime on demand, matches them with TMDB, supports individual previews and confirmed batch submissions, and then safely organizes media files and writes compatible metadata.

OScraper is designed for people who want a controlled, auditable alternative to unattended bulk renaming. Nothing is changed during scanning or preview, and an execution stops instead of overwriting conflicting media.

## Highlights

- **OpenList and local storage** — work with a constrained OpenList directory or a host directory mounted at `/media`.
- **Movies, TV shows, and anime** — parse titles, years, seasons, episodes, anime absolute episode numbers, and `{tmdbid-N}` markers.
- **TMDB-assisted matching** — search by title and year or select a precise TMDB ID before scraping.
- **Preview before execution** — inspect directory creation, rename operations, generated NFO files, posters, backdrops, and episode artwork.
- **Safe writes** — verify fresh directory fingerprints, reject stale previews, and never overwrite existing media paths.
- **Recoverable jobs** — run scraping through persistent bounded workers with per-operation checkpoints and retry support.
- **Media-server metadata** — generate movie, TV show, and episode NFO XML compatible with Kodi, Jellyfin, and Emby.
- **Multi-version movies** — organize same-directory or loose title/year variants into Jellyfin/Emby-style `Movie - Version.ext` files with editable version labels and shared `movie.nfo` metadata.
- **Operational visibility** — search job history, API logs, application logs, and administrator audit logs; export logs as CSV.
- **User-friendly interface** — responsive light/dark UI with English and Simplified Chinese.
- **Simple self-hosting** — one multi-platform image for `linux/amd64` and `linux/arm64`, backed by SQLite.

## How it works

```text
Connect storage → Create a constrained target → Scan candidates
       → Confirm the TMDB match → Review the immutable plan
       → Execute and monitor the persistent job
```

Scanning and preview are read-only. Confirm an individual plan or authorize automatic submission with **Scrape all**.

## Requirements

- Docker Engine with Docker Compose v2
- A TMDB v3 API key
- One of the following media sources:
  - an OpenList account and token with access to the selected media directory; or
  - a local host directory that Docker can mount into the container

For OpenList scraping, use a dedicated account limited to the media-library root whenever possible. Renaming and metadata writes require list, directory creation, move, rename, and upload permissions.

## Deploy with Docker Compose

OScraper images are published only to GitHub Container Registry:

```text
ghcr.io/hienao/oscraper
```

The example below follows the newest Beta for easy evaluation. For a controlled deployment, replace `beta` with an exact version from the GHCR package so upgrades and rollbacks stay deliberate.

### 1. Prepare the deployment directory

```bash
mkdir -p oscraper/media
cd oscraper
```

Create `compose.yaml`:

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
      MEDIA_GID: ${MEDIA_GID:-}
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

### 2. Create the environment file

Generate two independent secrets:

```bash
openssl rand -hex 32
openssl rand -base64 32
```

Create `.env` and place the first value in `JWT_SECRET` and the second value in `CREDENTIAL_ENCRYPTION_KEY`:

```dotenv
OSCRAPER_IMAGE=ghcr.io/hienao/oscraper:beta
JWT_SECRET=replace-with-the-first-generated-value
CREDENTIAL_ENCRYPTION_KEY=replace-with-the-second-generated-value
TZ=Asia/Shanghai

# Match the owner of HOST_MEDIA_DIR on Linux/NAS systems.
PUID=1000
PGID=1000
# Optional: host group that owns the media library when it differs from PGID.
MEDIA_GID=
UMASK=002

# Host directory exposed to local scrape targets as /media.
HOST_MEDIA_DIR=./media
MUSIC_HOST_DIR=./music

# Optional bounded worker counts; valid range: 1-4.
SCRAPE_WORKERS=2
SCAN_WORKERS=1
```

Keep `CREDENTIAL_ENCRYPTION_KEY` safe and unchanged. Existing OpenList tokens and TMDB keys cannot be decrypted if this key is lost or replaced.

On Linux and NAS systems, run `id YOUR_USERNAME` on the host and copy its UID and primary GID into `PUID` and `PGID`. If the media directory is owned by another group, set `MEDIA_GID` to that group's numeric ID; the container adds it as a supplementary group. The startup process initializes `/data` and `/cache`, then runs Nginx and OScraper as that non-root identity. It never changes `/media` ownership. `UMASK=002` allows owner/group writes; use `022` when group writes are not wanted.

If the GHCR package is private, authenticate before pulling it:

```bash
echo "$GHCR_TOKEN" | docker login ghcr.io -u YOUR_GITHUB_USERNAME --password-stdin
```

The token needs `read:packages` permission.

### 3. Start OScraper

```bash
docker compose pull
docker compose up -d
docker compose ps
```

Open <http://localhost:3113>. A healthy deployment also responds at:

```text
http://localhost:3113/api/health/live
http://localhost:3113/api/health/ready
```

The first login uses the one-time credentials `admin/admin`. OScraper immediately requires you to replace both the administrator username and password before continuing.

## First-time setup

1. Open **Settings**, enter your TMDB v3 API key, choose the metadata language and region, save, and run the connection test.
2. For OpenList, open **Connections**, add the server URL and token, define the account root, and verify the connection.
3. Open **Targets** and create a movie, TV, or anime target:
   - choose an OpenList connection and a directory below its allowed root; or
   - choose **Local**, select the media type and local root, then use that root or browse to a subdirectory.
4. Enable media renaming only if OScraper should organize existing directories and filenames. Metadata can still be generated when renaming is disabled.
5. Run a scan, review the detected candidates, correct the TMDB match if necessary, and inspect the complete preview.
6. Confirm execution only when every rename and generated artifact is correct, then monitor progress under **Jobs**.

For a first real run, use a small, recoverable copy of your library rather than the main media collection.

### Local movie versions

Place the versions directly in one movie folder under your local movie target. Scan and open the TMDB preview. For 2–8 main videos, the preview reads dimensions, available dynamic range, video codec, audio codecs and languages, and duration. Labels retain named cuts and start with resolution. Ties use the first distinguishing details, such as `1080p HDR10` and `1080p SDR`. Duration never determines the cut.

Edit labels and apply them to refresh the preview. Missing or duplicate labels block execution. Enable media renaming and confirm execution to rename the videos and their matching subtitles and external audio. Confirmed batches use the same rules and skip conflicts. Scans and previews leave media untouched.

The image includes ffprobe. For a standalone backend, put ffprobe with the `fd` protocol on PATH. Failed probes fall back to filename parsing. OpenList and single-version movies skip probing.

### Scrape all

Check the scan number and media count before confirming. The batch uses that scan even if another tab scans again. Already scraped media is excluded unless you opt in. A saved TMDB ID or a single search result with a valid plan can trigger automatic submission, including enabled renames, without further confirmation. Ambiguous matches and blocked plans are skipped.

After refreshing or closing the dialog, select **Scan media** on the same target to reopen its queued or running batch. With no active batch, this starts a new scan. **Stop** skips the remaining media. Submitted jobs keep running under **Jobs**. Repeated TMDB rate limits stop the batch automatically and mark remaining items as skipped due to rate limiting. Rescan after jobs finish to refresh media status.

## Storage and permissions

| Mount | Purpose | Persistence |
| --- | --- | --- |
| `/data` | SQLite database, migrations, and persistent job workspace | Required; stored in `oscraper-data` |
| `/cache` | API and application logs plus temporary cache | Recommended; stored in `oscraper-cache` |
| `/media` | Host media exposed to local scrape targets | Required only for local targets |

The container starts with the minimum root privileges needed to initialize `/data` and `/cache`, then runs Nginx and OScraper as the configured non-root `PUID:PGID`. The directory configured by `HOST_MEDIA_DIR` must already be readable by that identity for scans and writable for renaming or metadata generation. OScraper never changes media-library ownership. Symbolic links inside local targets are intentionally ignored or rejected.

OScraper supports a single application instance. Do not attach the same `/data` volume to multiple running containers because the application uses SQLite and local job checkpoints.

## Updating

Review available tags in the [GHCR package](https://github.com/hienao/OScraper/pkgs/container/oscraper), back up the persistent data volume, and change `OSCRAPER_IMAGE` to the desired exact version. Then run:

```bash
docker compose pull
docker compose up -d
docker compose ps
```

The `beta` tag follows the newest Beta whenever you pull again. Stable releases also publish `latest`, but controlled and production deployments should pin an exact version.

## Troubleshooting

View container logs:

```bash
docker compose logs --tail=200 oscraper
```

Common checks:

- **The container does not start** — verify that `JWT_SECRET` has at least 32 characters and that `CREDENTIAL_ENCRYPTION_KEY` is a raw 32-byte value or a Base64-encoded 32-byte value.
- **Local media is unavailable** — run `id YOUR_USERNAME`, set matching `PUID`/`PGID` (or the media owner's group as `MEDIA_GID`), and verify `HOST_MEDIA_DIR` and Docker file sharing. The local-storage status response shows the effective UID and all group IDs.
- **OpenList testing fails** — verify the server URL, token, account-root path, and required permissions.
- **TMDB testing fails** — verify the API key, metadata region/language, proxy, and outbound network access.
- **A preview becomes stale** — the source directory changed after scanning; scan it again and create a new preview.
- **A job reports a destination conflict** — inspect the existing destination and create a new plan; OScraper will not overwrite it.
- **A job was interrupted** — inspect storage state and retry it from the saved checkpoint on the **Jobs** page.

For backup, recovery, permissions, gray release, and failure handling, see the [operations guide](docs/operations.md).

## Current limitations

- OScraper is an on-demand scraper; scheduled scans are not included in the current release.
- It organizes existing media and writes metadata; it does not generate STRM files.
- It does not automatically refresh Kodi, Jellyfin, or Emby libraries after a job.
- Local targets cannot follow symbolic links or move media across filesystems.
- Multi-instance deployments sharing one database are not supported.

## Documentation

- [Operations and recovery](docs/operations.md)
- [Release channels and image tags](docs/release.md)
- [Architecture and design](docs/design.md)

## License

Copyright © 2026 hienao.

OScraper's original source code and documentation are licensed under the [Creative Commons Attribution-NoDerivatives 4.0 International License](LICENSE) (`CC-BY-ND-4.0`). You may copy and redistribute unmodified material with attribution, including for commercial purposes. You may not distribute modified, adapted, or derivative versions. Third-party components remain subject to their respective licenses.

### Multiple local roots

Movies, TV and anime use `LOCAL_MEDIA_ROOT` (default `/media`). A nonempty `LOCAL_MEDIA_ROOTS` replaces that setting. Its first entry is the default. For example, add `- /srv/films:/films:ro` under Compose volumes and set `LOCAL_MEDIA_ROOTS=/media,/films`. Keep roots used by existing targets. Music uses its own `MUSIC_MEDIA_ROOTS`. New music targets prefer readable `/music`, then the first readable entry. For a legacy library alone, set it to `/media/music`.

Use comma-separated absolute container paths. To share a directory, explicitly include it in both lists. Avoid system directories. The app rejects `/`, traversal and symbolic links. Read-only mounts support scanning. Writes still require host permissions and confirmation. Edits preserve saved paths. Restore missing mounts or explicitly select another root. Enabled targets cannot overlap.

### Music roots and safety

Music scanning uses `MUSIC_MEDIA_ROOTS`, a comma-separated list of container paths. Its default is `/media/music,/music`. Compose mounts `MUSIC_HOST_DIR` at `/music`; set it to your host library, then use `GET /api/music/roots` to obtain selectable roots. Paths outside configured roots, remote URLs, and symlink escapes return `music.path_not_allowed` or `music.remote_read_only`. MP3, FLAC, and M4A tag writes and renames require authorized local paths and write permission, and preview paths are checked again before execution.

### Music targets

In Scrape Targets, select a local directory and Music (`library_type=music`). Select a local root and optionally browse to a subdirectory. Scan the target, open music processing, review the preview and confirm execution. Enable renaming on the target before requesting it. MP3, FLAC and M4A support tag writes. OGG, Opus and WAV support scanning and renaming only. OpenList music targets are read-only. Remote music scanning is currently unavailable.

Scan with `POST /api/scrape-targets/:id/music/scans`. GET on that path returns the latest snapshot. Initially all tracks are checked, including those beyond the first 50 displayed. Clear the selection to choose a subset. Only checked tracks enter the local preview and confirmation. Backups are on by default. Local preview makes no provider requests.

Local previews make no external requests. **Find online matches** searches NetEase Cloud Music → QQ Music → iTunes Search (China) → MusicBrainz by default. Saved order and switches take precedence. In Settings → Music metadata sources, test, reorder or disable sources. The built-ins work anonymously. Empty results, errors, timeouts and throttling trigger fallback. The first usable list stops the search. Optional [HTTPS gateways](docs/operations.md#music-metadata-sources) override NetEase or QQ.

Matching sends selected titles, artists and albums (possibly derived from filenames) to each source reached. NetEase may also receive song IDs for details. Browsers load available covers from external image hosts for display only. No audio or lyrics are requested. Check the artist, album and release year, especially for covers and live recordings. Retry failed tracks separately. Keep local tags or select a candidate per track, then review the replacement preview and confirm to apply changes.

While matching runs, filter by status, open a track, switch versions and compare eight tags. Missing candidate fields keep their local values. Retry one failure or all failures. **Preselect high-confidence matches** is off by default. It requires a single result, matching title and artist, verified durations within both 2 seconds and 1%, and no version conflict. Turning it off removes only automatic picks. After matching, **Review selected changes** generates a new plan containing only adopted tracks. Files change only after explicit confirmation. See [live matching](docs/operations.md#live-matching) for limitations.

Use [background preview jobs](docs/operations.md#music-preview-jobs) for target workflows. A same-tab refresh restores the job. Rescan after changes, server restart or 24 hours. The synchronous `/api/music/preview` endpoint and the legacy `/music` path picker still support local paths under authorized roots and can traverse whole directories.
