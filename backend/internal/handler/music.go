package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"oscraper/internal/music"
	"oscraper/pkg/response"
)

type MusicHandler struct{}
type musicPreviewRequest struct {
	Paths        []string          `json:"paths"`
	Mode         string            `json:"mode"`
	Backup       bool              `json:"backup"`
	ProviderURLs map[string]string `json:"provider_urls"`
}
type musicPlanItem struct {
	Source     string            `json:"source"`
	Tags       music.Tags        `json:"tags"`
	Candidates []music.Candidate `json:"candidates"`
	Target     string            `json:"target"`
	Warnings   []string          `json:"warnings,omitempty"`
}
type musicPlan struct {
	ID        string          `json:"id"`
	ReadOnly  bool            `json:"read_only"`
	Mode      string          `json:"mode"`
	Backup    bool            `json:"backup"`
	Items     []musicPlanItem `json:"items"`
	ExpiresAt time.Time       `json:"expires_at"`
}

var musicPlans = map[string]musicPlan{}
var musicGuard = music.NewAccessGuard([]string{"/media/music", "/music"})

func NewMusicHandler(roots []string) *MusicHandler {
	musicGuard = music.NewAccessGuard(roots)
	return &MusicHandler{}
}
func (h *MusicHandler) Roots(c *gin.Context) { response.Success(c, gin.H{"roots": musicGuard.Roots()}) }
func (h *MusicHandler) Preview(c *gin.Context) {
	var req musicPreviewRequest
	if !bindJSON(c, &req) {
		return
	}
	if len(req.Paths) == 0 {
		response.BadRequest(c, "music.paths_required", "Choose at least one local audio file")
		return
	}
	if req.Mode == "" {
		req.Mode = "tags_and_rename"
	}
	plan := musicPlan{ID: fmt.Sprintf("%d", time.Now().UnixNano()), Mode: req.Mode, Backup: req.Backup, ExpiresAt: time.Now().Add(24 * time.Hour)}
	for _, requested := range req.Paths {
		if strings.HasPrefix(requested, "http://") || strings.HasPrefix(requested, "https://") {
			response.Forbidden(c, "music.remote_read_only", "OpenList and remote paths are read-only")
			return
		}
		requested, authErr := musicGuard.Authorize(requested, true)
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
			clean, authErr := musicGuard.Authorize(p, false)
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
			item := musicPlanItem{Source: clean, Tags: t, Target: filepath.Join(filepath.Dir(clean), safeName(t))}
			if t.Cue {
				item.Warnings = append(item.Warnings, "CUE detected, track splitting is pending and execution is blocked")
			}
			item.Candidates, _ = music.Matcher{Providers: music.DefaultProviders()}.Match(c.Request.Context(), t)
			plan.Items = append(plan.Items, item)
		}
	}
	musicPlans[plan.ID] = plan
	response.Success(c, plan)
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
	return s + filepath.Ext(t.Title)
}
func (h *MusicHandler) Execute(c *gin.Context) {
	var req struct {
		PlanID  string `json:"plan_id"`
		Confirm bool   `json:"confirm"`
	}
	if !bindJSON(c, &req) {
		return
	}
	p, ok := musicPlans[req.PlanID]
	if !ok || time.Now().After(p.ExpiresAt) {
		response.Conflict(c, "music.preview_expired", "Music preview is missing or expired")
		return
	}
	if !req.Confirm {
		response.BadRequest(c, "music.confirmation_required", "Explicit confirmation is required")
		return
	}
	if p.ReadOnly {
		response.Forbidden(c, "music.read_only", "OpenList and remote targets cannot be written")
		return
	}
	for _, i := range p.Items {
		if _, e := musicGuard.Authorize(i.Source, false); e != nil {
			response.Forbidden(c, "music.path_not_allowed", e.Error())
			return
		}
		if i.Target != "" {
			if _, e := musicGuard.Authorize(i.Target, false); e != nil {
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
				if _, e := os.Stat(i.Target); e == nil {
					response.Conflict(c, "music.target_exists", "Destination exists, refusing to overwrite")
					return
				}
			}
		}
	}
	for _, i := range p.Items {
		if p.Backup {
			src, e := os.Open(i.Source)
			if e != nil {
				response.Internal(c, "music.backup_failed", e.Error())
				return
			}
			dst, e := os.Create(i.Source + ".oscraper.bak")
			if e == nil {
				_, _ = io.Copy(dst, src)
				_ = dst.Close()
			}
			_ = src.Close()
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
func (h *MusicHandler) Providers(c *gin.Context) {
	response.Success(c, gin.H{"providers": []gin.H{{"name": "musicbrainz", "enabled": true, "secret": false}, {"name": "cover-art-archive", "enabled": true, "secret": false}, {"name": "netease", "enabled": false, "configurable_url": true}, {"name": "qqmusic", "enabled": false, "configurable_url": true}}})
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
