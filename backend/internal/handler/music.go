package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/gin-gonic/gin"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/internal/repository"
	"oscraper/pkg/response"
)

type MusicHandler struct {
	mu          sync.Mutex
	guard       *music.AccessGuard
	scans       map[uint]musicScan
	jobs        map[string]*musicJob
	plans       map[string]musicPlan
	localSlots  chan struct{}
	onlineSlots chan struct{}
	providers   []music.Provider
	targets     *repository.TargetRepository
	db          *gorm.DB
}
type musicScan struct {
	root      string
	entries   map[uint]musicEntry
	ID        string             `json:"id"`
	TargetID  uint               `json:"target_id"`
	Status    string             `json:"status"`
	Error     string             `json:"error,omitempty"`
	Tracks    []model.MusicTrack `json:"tracks,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
}

type musicPreviewRequest struct {
	TargetID     uint              `json:"target_id"`
	Paths        []string          `json:"paths"`
	Mode         string            `json:"mode"`
	Backup       bool              `json:"backup"`
	ScanID       json.RawMessage   `json:"scan_id"`
	TrackIDs     json.RawMessage   `json:"track_ids"`
	ProviderURLs map[string]string `json:"provider_urls"`
}
type musicPlanItem struct {
	Before     *music.Tags       `json:"before,omitempty"`
	Selected   string            `json:"selected,omitempty"`
	Match      string            `json:"match,omitempty"`
	TrackID    uint              `json:"track_id,omitempty"`
	Source     string            `json:"source"`
	Tags       music.Tags        `json:"tags"`
	Candidates []music.Candidate `json:"candidates"`
	Target     string            `json:"target"`
	Warnings   []string          `json:"warnings,omitempty"`
}
type musicPlan struct {
	ReviewJob  string `json:"job_id,omitempty"`
	BasePlanID string `json:"base_plan_id,omitempty"`
	Revision   uint64 `json:"revision,omitempty"`
	root       string
	ID         string          `json:"id"`
	TargetID   uint            `json:"target_id,omitempty"`
	ScanID     string          `json:"scan_id,omitempty"`
	ReadOnly   bool            `json:"read_only"`
	Mode       string          `json:"mode"`
	Backup     bool            `json:"backup"`
	Items      []musicPlanItem `json:"items"`
	ExpiresAt  time.Time       `json:"expires_at"`
}

func NewMusicHandler(db *gorm.DB, roots []string) *MusicHandler {
	return &MusicHandler{
		targets: repository.NewTargetRepository(db), db: db, guard: music.NewAccessGuard(roots),
		scans: make(map[uint]musicScan), jobs: make(map[string]*musicJob), plans: make(map[string]musicPlan),
		providers: music.DefaultProviders(), localSlots: make(chan struct{}, 4), onlineSlots: make(chan struct{}, 4),
	}
}

func (h *MusicHandler) localTarget(c *gin.Context, id uint) *model.ScrapeTarget {
	t, err := h.targets.Find(id)
	if err != nil || t.LibraryType != "music" {
		response.NotFound(c, "target.not_found", "Music target not found")
		return nil
	}
	if !t.Enabled {
		response.Conflict(c, "music.disabled", "Music target is disabled")
		return nil
	}
	if t.SourceType != "local" {
		response.Forbidden(c, "music.remote_read_only", "Remote music scanning is unavailable. OpenList is read-only")
		return nil
	}
	root, err := h.guard.Authorize(t.RootPath, true)
	if err != nil || root != t.RootPath {
		response.Forbidden(c, "music.path_not_allowed", "Music root is unavailable")
		return nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		response.Conflict(c, "music.unavailable", "Music directory unavailable")
		return nil
	}
	return t
}

func (h *MusicHandler) ScanTarget(c *gin.Context) {
	id, ok := targetID(c)
	if !ok {
		return
	}
	target := h.localTarget(c, id)
	if target == nil {
		return
	}
	root := target.RootPath
	scan := musicScan{ID: fmt.Sprintf("%d", time.Now().UnixNano()), TargetID: uint(id), Status: "running", CreatedAt: time.Now()}
	scan.root = root
	h.mu.Lock()
	if h.scans[id].Status == "running" {
		h.mu.Unlock()
		response.Conflict(c, "music.busy", "Scan already running")
		return
	}
	h.invalidateMusic(id)
	h.scans[id] = scan
	h.mu.Unlock()
	scan.entries = make(map[uint]musicEntry)
	tracks, err := h.scan(id, root, scan.entries)
	scan.Status = "succeeded"
	scan.Tracks = tracks
	if err != nil {
		scan.Status = "failed"
		scan.Error = err.Error()
	}
	h.mu.Lock()
	h.scans[id] = scan
	h.mu.Unlock()
	response.Created(c, scan)
}

func (h *MusicHandler) scan(id uint, root string, entries map[uint]musicEntry) ([]model.MusicTrack, error) {
	paths, err := music.Scan(root)
	if err != nil {
		return nil, err
	}
	guard := music.NewAccessGuard([]string{root})
	var tracks []model.MusicTrack
	var files []musicEntry
	for _, p := range paths {
		clean, err := guard.Authorize(p, false)
		if err != nil || clean != p {
			return nil, fmt.Errorf("unsafe music path")
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid audio file")
		}
		tags, err := music.Parse(p)
		if err != nil {
			return nil, err
		}
		tr := model.MusicTrack{TargetID: &id, Path: p, Artist: tags.Artist, AlbumArtist: tags.AlbumArtist, Album: tags.Album, Title: tags.Title, Genre: tags.Genre, Codec: tags.Codec, TrackNumber: tags.TrackNumber, DiscNumber: tags.DiscNumber, Year: tags.Year, Duration: tags.Duration, Bitrate: tags.Bitrate, SampleRate: tags.SampleRate, Channels: tags.Channels, EmbeddedArtwork: tags.EmbeddedArtwork, Cue: tags.Cue}
		files = append(files, musicEntry{p, info, tags, sync.OnceValue(func() music.Tags {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return music.AudioInfo(ctx, root, p, info, tags)
		})})
		tracks = append(tracks, tr)
	}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("target_id = ?", id).Delete(&model.MusicTrack{}).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND enabled = ? AND root_path = ? AND library_type = ? AND source_type = ?", id, true, root, "music", "local").First(&model.ScrapeTarget{}).Error; err != nil {
			return err
		}
		if len(tracks) > 0 {
			return tx.CreateInBatches(&tracks, 30).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, t := range tracks {
		entries[t.ID] = files[i]
	}
	return tracks, nil
}

func (h *MusicHandler) GetScan(c *gin.Context) {
	id, ok := targetID(c)
	if !ok {
		return
	}
	target := h.localTarget(c, id)
	if target == nil {
		return
	}
	h.mu.Lock()
	scan, found := h.scans[id]
	h.mu.Unlock()
	if !found || scan.root != target.RootPath || (c.Param("scanId") != "" && c.Param("scanId") != scan.ID) {
		if c.Param("scanId") != "" {
			response.NotFound(c, "music.scan_not_found", "Music scan not found")
		} else {
			response.Success(c, nil)
		}
		return
	}
	response.Success(c, scan)
}

func (h *MusicHandler) Roots(c *gin.Context) {
	if raw, ok := c.GetQuery("target_id"); ok {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || id == 0 {
			response.BadRequest(c, "music.invalid_target", "Invalid target")
			return
		}
		t := h.localTarget(c, uint(id))
		if t == nil {
			return
		}
		response.Success(c, gin.H{"target_id": id, "roots": []string{t.RootPath}})
		return
	}
	response.Success(c, gin.H{"roots": h.guard.Roots()})
}
func (h *MusicHandler) Preview(c *gin.Context) {
	req := musicPreviewRequest{Backup: true}
	if !bindJSON(c, &req) {
		return
	}
	if req.ScanID != nil || req.TrackIDs != nil {
		response.BadRequest(c, "music.jobs_required", "Use preview-jobs for scan selections")
		return
	}
	guard := h.guard
	if req.Mode == "" {
		req.Mode = "tags_and_rename"
	}
	if req.Mode != "tags" && req.Mode != "rename" && req.Mode != "tags_and_rename" {
		response.BadRequest(c, "music.invalid_mode", "Invalid music mode")
		return
	}
	if req.TargetID != 0 {
		if req.Paths != nil {
			response.BadRequest(c, "music.paths_forbidden", "Use target_id only")
			return
		}
		target := h.localTarget(c, req.TargetID)
		if target == nil {
			return
		}
		if req.Mode != "tags" && !target.RenameEnabled {
			response.Forbidden(c, "music.rename_disabled", "Rename disabled")
			return
		}
		guard = music.NewAccessGuard([]string{target.RootPath})
		req.Paths = []string{target.RootPath}
	} else if len(req.Paths) == 0 {
		response.BadRequest(c, "music.paths_required", "Choose at least one local audio file")
		return
	}

	plan := musicPlan{root: req.Paths[0], ID: fmt.Sprintf("%d", time.Now().UnixNano()), TargetID: req.TargetID, Mode: req.Mode, Backup: req.Backup, ExpiresAt: time.Now().Add(24 * time.Hour)}
	for _, requested := range req.Paths {
		if strings.HasPrefix(requested, "http://") || strings.HasPrefix(requested, "https://") {
			response.Forbidden(c, "music.remote_read_only", "OpenList and remote paths are read-only")
			return
		}
		requested, authErr := guard.Authorize(requested, true)
		if authErr != nil {
			response.Forbidden(c, "music.path_not_allowed", authErr.Error())
			return
		}
		paths := []string{requested}
		if st, statErr := os.Stat(requested); statErr == nil && st.IsDir() {
			if scanned, scanErr := music.Scan(requested); scanErr == nil {
				paths = scanned
			}
		}
		for _, p := range paths {
			clean, authErr := guard.Authorize(p, false)
			if authErr != nil {
				response.Forbidden(c, "music.path_not_allowed", authErr.Error())
				return
			}
			if strings.HasPrefix(clean, "http://") || strings.HasPrefix(clean, "https://") {
				plan.ReadOnly = true
				plan.Items = append(plan.Items, musicPlanItem{Source: p, Warnings: []string{"OpenList/remote targets are read-only"}})
				continue
			}
			t, e := music.Parse(clean)
			if e != nil {
				plan.Items = append(plan.Items, musicPlanItem{Source: p, Warnings: []string{e.Error()}})
				continue
			}
			plan.Items = append(plan.Items, newMusicItem(clean, t))
		}
	}
	h.mu.Lock()
	for k, v := range h.plans {
		if time.Now().After(v.ExpiresAt) {
			delete(h.plans, k)
		}
	}
	h.plans[plan.ID] = plan
	h.mu.Unlock()
	response.Success(c, plan)
}
func newMusicItem(path string, t music.Tags) musicPlanItem {
	item := musicPlanItem{Source: path, Tags: t, Target: filepath.Join(filepath.Dir(path), safeName(t)+filepath.Ext(path))}
	if t.Cue {
		item.Warnings = []string{"CUE detected, track splitting is pending and execution is blocked"}
	}
	return item
}
func safeName(t music.Tags) string {
	parts := []string{t.Artist, t.Album}
	if t.TrackNumber > 0 {
		parts = append(parts, fmt.Sprintf("%02d", t.TrackNumber))
	}
	parts = append(parts, t.Title)
	s := strings.Join(parts, " - ")
	for _, r := range []string{"/", "\\", ":", "*", "?", "\"", "<", ">", "|"} {
		s = strings.ReplaceAll(s, r, "_")
	}
	return s
}
func (h *MusicHandler) Execute(c *gin.Context) {
	var req struct {
		TargetID uint   `json:"target_id"`
		PlanID   string `json:"plan_id"`
		Confirm  bool   `json:"confirm"`
	}
	if !bindJSON(c, &req) {
		return
	}
	h.mu.Lock()
	p, ok := h.plans[req.PlanID]
	scan := h.scans[p.TargetID]
	h.mu.Unlock()
	if !ok || time.Now().After(p.ExpiresAt) {
		response.Conflict(c, "music.preview_expired", "Music preview is missing or expired")
		return
	}
	if !req.Confirm {
		response.BadRequest(c, "music.confirmation_required", "Explicit confirmation is required")
		return
	}
	guard := h.guard
	if req.TargetID != p.TargetID {
		response.Conflict(c, "music.target_mismatch", "Wrong target")
		return
	}
	if p.TargetID != 0 {
		t := h.localTarget(c, p.TargetID)
		if t == nil {
			return
		}
		if t.RootPath != p.root || (p.Mode != "tags" && !t.RenameEnabled) {
			response.Conflict(c, "music.changed", "Target changed")
			return
		}
		guard = music.NewAccessGuard([]string{t.RootPath})
	}
	if p.ReadOnly {
		response.Forbidden(c, "music.read_only", "OpenList and remote targets cannot be written")
		return
	}
	seen := map[string]bool{}
	for _, i := range p.Items {
		if i.Target == "" || (p.Mode != "tags" && seen[i.Target]) {
			response.Conflict(c, "music.invalid_plan", "Invalid or duplicate destination")
			return
		}
		seen[i.Target] = true
		if p.ScanID != "" {
			if scan.ID != p.ScanID || !scan.entries[i.TrackID].valid(guard) {
				response.Conflict(c, "music.rescan", "File changed. Rescan music")
				return
			}
		} else if clean, e := guard.Authorize(i.Source, false); e != nil || clean != i.Source {
			response.Forbidden(c, "music.path_not_allowed", "Source unavailable")
			return
		}
		if i.Target != "" {
			if _, e := guard.Authorize(i.Target, false); e != nil {
				response.Forbidden(c, "music.path_not_allowed", e.Error())
				return
			}
		}
		for _, w := range i.Warnings {
			if strings.Contains(w, "CUE") {
				response.Conflict(c, "music.cue_pending", w)
				return
			}
		}
		if p.Mode == "rename" || p.Mode == "tags_and_rename" {
			if i.Target != i.Source {
				if _, e := os.Lstat(i.Target); !os.IsNotExist(e) {
					response.Conflict(c, "music.target_exists", "Destination exists, refusing to overwrite")
					return
				}
			}
		}
	}
	// Planning and checking a large subset may take time. Re-read the
	// target permissions before consuming the reviewed plan.
	if p.ReviewJob != "" {
		target := h.localTarget(c, p.TargetID)
		if target == nil {
			return
		}
		if target.RootPath != p.root || (p.Mode != "tags" && !target.RenameEnabled) {
			response.Conflict(c, "music.changed", "Target changed")
			return
		}
	}
	h.mu.Lock()
	_, ok = h.plans[p.ID]
	ok = ok && time.Now().Before(p.ExpiresAt)
	// A live session can only execute its current, immutable subset preview.
	if p.ReviewJob != "" {
		job := h.jobs[p.ReviewJob]
		ok = ok && job != nil && job.req.Live && job.Status == "succeeded" && job.PlanID == p.BasePlanID && job.review == p.ID && job.revision == p.Revision
	} else {
		for _, job := range h.jobs {
			if job.req.Live && job.PlanID == p.ID {
				ok = false
				break
			}
		}
	}
	if ok {
		delete(h.plans, p.ID)
	}
	if ok && p.ScanID != "" {
		h.invalidateMusic(p.TargetID)
	}
	h.mu.Unlock()
	if !ok {
		response.Conflict(c, "music.used", "Plan already used")
		return
	}
	for _, i := range p.Items {
		if p.ScanID != "" && !scan.entries[i.TrackID].valid(guard) {
			response.Conflict(c, "music.rescan", "File changed. Rescan music")
			return
		}
		if p.Backup {
			src, e := os.Open(i.Source)
			if e != nil {
				response.Internal(c, "music.backup_failed", e.Error())
				return
			}
			dst, e := os.OpenFile(i.Source+".oscraper.bak", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e == nil {
				_, e = io.Copy(dst, src)
				if closeErr := dst.Close(); e == nil {
					e = closeErr
				}
			}
			_ = src.Close()
			if e != nil {
				response.Internal(c, "music.backup_failed", e.Error())
				return
			}
		}
		if p.Mode == "tags" || p.Mode == "tags_and_rename" {
			if e := music.NewWriter().Write(i.Source, i.Tags, nil); e != nil {
				response.Internal(c, "music.tag_write_failed", e.Error())
				return
			}
			if e := music.NewWriter().Verify(i.Source, i.Tags); e != nil {
				response.Internal(c, "music.tag_verify_failed", e.Error())
				return
			}
		}
		if p.Mode == "rename" || p.Mode == "tags_and_rename" {
			if e := os.Rename(i.Source, i.Target); e != nil {
				response.Internal(c, "music.rename_failed", e.Error())
				return
			}
		}
	}
	response.Success(c, gin.H{"plan_id": p.ID, "executed": true, "note": "Tags were written and verified where supported; backups and renames completed safely"})
}
func (h *MusicHandler) Artwork(c *gin.Context) {
	u := c.Query("url")
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		response.BadRequest(c, "music.invalid_artwork_url", "Only HTTP(S) artwork URLs are allowed")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "OScraper/0.1 music-metadata")
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		response.Error(c, 502, "music.artwork_failed", "Artwork download failed")
		return
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		response.Error(c, 502, "music.artwork_failed", "Artwork download failed")
		return
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	sum := sha256.Sum256(b)
	response.Success(c, gin.H{"sha256": hex.EncodeToString(sum[:]), "content_type": r.Header.Get("Content-Type"), "bytes": len(b), "preview": "downloaded"})
}
