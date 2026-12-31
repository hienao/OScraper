package handler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"oscraper/internal/music"
	"oscraper/pkg/response"
)

type musicEntry struct {
	path  string
	info  os.FileInfo
	tags  music.Tags
	audio func() music.Tags
}

func (e musicEntry) valid(g *music.AccessGuard) bool {
	if p, err := g.Authorize(e.path, false); err != nil || p != e.path {
		return false
	}
	st, err := os.Lstat(e.path)
	if err != nil || !os.SameFile(e.info, st) || e.info.Size() != st.Size() || !st.ModTime().Equal(e.info.ModTime()) {
		return false
	}
	_, err = os.Lstat(strings.TrimSuffix(e.path, filepath.Ext(e.path)) + ".cue")
	return (err == nil && e.tags.Cue) || (os.IsNotExist(err) && !e.tags.Cue)
}

type musicJobRequest struct {
	Live     bool     `json:"live"`
	RetryJob string   `json:"retry_job,omitempty"`
	TargetID uint     `json:"target_id"`
	ScanID   string   `json:"scan_id"`
	TrackIDs []uint   `json:"track_ids"`
	Mode     string   `json:"mode"`
	Backup   bool     `json:"backup"`
	PlanID   string   `json:"plan_id"`
	Paths    []string `json:"paths"`
}
type musicProgress struct {
	Live      bool   `json:"live,omitempty"`
	Version   uint64 `json:"version,omitempty"`
	ID        string `json:"id"`
	TargetID  uint   `json:"target_id"`
	ScanID    string `json:"scan_id"`
	PlanID    string `json:"plan_id,omitempty"`
	Online    bool   `json:"online"`
	Status    string `json:"status"`
	Total     int    `json:"total"`
	Succeeded int    `json:"succeeded"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
}
type musicJob struct {
	*matchBoard
	providers []music.Provider
	prior     []musicPlanItem
	musicProgress
	req     musicJobRequest
	cancel  context.CancelFunc
	result  musicPlan
	expires time.Time
}

// All job transitions, including publication and revocation, hold h.mu.
func (h *MusicHandler) revoke(j *musicJob) {
	h.dropReview(j)
	j.cancel()
	delete(h.jobs, j.ID)
	if !j.Online {
		delete(h.plans, j.PlanID)
	}
}
func (h *MusicHandler) invalidateMusic(id uint) {
	for _, j := range h.jobs {
		if j.TargetID == id || time.Now().After(j.expires) {
			h.revoke(j)
		}
	}
}
func (h *MusicHandler) StartMusicJob(c *gin.Context) {
	r := musicJobRequest{Backup: true}
	if !bindJSON(c, &r) {
		return
	}
	if (r.Live && (r.PlanID == "" || r.RetryJob != "")) || r.TargetID == 0 || r.ScanID == "" || len(r.TrackIDs) == 0 || r.Paths != nil || (r.Mode != "rename" && r.Mode != "tags" && r.Mode != "tags_and_rename") {
		response.BadRequest(c, "music.selection", "Choose tracks and a mode from a completed scan")
		return
	}
	// Avoid filesystem calls on the submission and polling paths.
	t, err := h.targets.Find(r.TargetID)
	if err != nil || !t.Enabled || t.LibraryType != "music" || t.SourceType != "local" || (r.Mode != "tags" && !t.RenameEnabled) {
		response.Forbidden(c, "music.unavailable", "Music target or operation unavailable")
		return
	}
	var providers []music.Provider
	if r.PlanID != "" {
		_, providers, err = h.sources()
		if err != nil {
			response.Internal(c, "music.settings", "Cannot load music settings")
			return
		}
	}
	slices.Sort(r.TrackIDs)
	h.mu.Lock()
	scan := h.scans[r.TargetID]
	expires := scan.CreatedAt.Add(24 * time.Hour)
	if scan.ID != r.ScanID || scan.root != t.RootPath || scan.Status != "succeeded" || !time.Now().Before(expires) {
		h.mu.Unlock()
		response.Conflict(c, "music.rescan", "Scan changed or expired. Rescan music")
		return
	}
	for i, id := range r.TrackIDs {
		if _, ok := scan.entries[id]; !ok || (i > 0 && id == r.TrackIDs[i-1]) {
			h.mu.Unlock()
			response.BadRequest(c, "music.selection", "Invalid track selection")
			return
		}
	}
	online := r.PlanID != ""
	var prior []musicPlanItem
	if online {
		p, ok := h.plans[r.PlanID]
		if !ok || p.ReviewJob != "" || time.Now().After(p.ExpiresAt) || p.ScanID != scan.ID || p.TargetID != r.TargetID || p.Mode != r.Mode || p.Backup != r.Backup || len(p.Items) != len(r.TrackIDs) {
			h.mu.Unlock()
			response.Conflict(c, "music.preview_expired", "Generate a new preview")
			return
		}
		for i, item := range p.Items {
			if item.TrackID != r.TrackIDs[i] {
				h.mu.Unlock()
				response.BadRequest(c, "music.selection", "Selection differs from preview")
				return
			}
		}
	}
	for _, j := range h.jobs {
		if time.Now().After(j.expires) {
			h.revoke(j)
			continue
		}
		if j.TargetID != r.TargetID || j.Online != online {
			continue
		}
		if j.Status == "running" && j.req.Live == r.Live && j.req.RetryJob == r.RetryJob && j.req.PlanID == r.PlanID && j.req.Mode == r.Mode && j.req.Backup == r.Backup && slices.Equal(j.req.TrackIDs, r.TrackIDs) {
			progress := j.musicProgress
			h.mu.Unlock()
			response.Accepted(c, progress)
			return
		}
	}
	if r.RetryJob != "" {
		old := h.jobs[r.RetryJob]
		if !online || old == nil || old.req.Live || !old.Online || old.Status != "succeeded" || old.PlanID != r.PlanID || old.Failed == 0 || time.Now().After(old.expires) {
			h.mu.Unlock()
			response.Conflict(c, "music.retry", "Failed matching task unavailable")
			return
		}
		prior = old.result.Items
	}
	if !online {
		h.invalidateMusic(r.TargetID)
	} else {
		for _, j := range h.jobs {
			if j.TargetID == r.TargetID && j.Online {
				h.revoke(j)
			}
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	j := &musicJob{prior: prior, providers: providers, req: r, cancel: cancel, expires: expires, musicProgress: musicProgress{
		Live: !online || r.Live, ID: uuid.NewString(), TargetID: r.TargetID, ScanID: r.ScanID, Online: online,
		PlanID: r.PlanID, Status: "running", Total: len(r.TrackIDs),
	}}
	if r.Live {
		j.initBoard(h.plans[r.PlanID])
	}
	h.jobs[j.ID] = j
	progress := j.musicProgress
	h.mu.Unlock()
	go h.runMusic(ctx, j, scan)
	response.Accepted(c, progress)
}

func (h *MusicHandler) failMusicJob(ctx context.Context, j *musicJob, reason, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	j.Failed++
	j.Reason, j.Error, j.Status = reason, message, "failed"
	if j.Online {
		delete(h.plans, j.PlanID)
	}
}

func (h *MusicHandler) runMusic(ctx context.Context, j *musicJob, s musicScan) {
	defer j.cancel()
	slots := h.localSlots
	if j.Online {
		slots = h.onlineSlots
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return
	}
	if j.req.Live {
		h.runBoard(ctx, j, s)
		return
	}
	p := musicPlan{ID: j.req.PlanID, TargetID: s.TargetID, ScanID: s.ID, root: s.root, Mode: j.req.Mode, Backup: j.req.Backup, ExpiresAt: j.expires}
	if !j.Online {
		p.ID = uuid.NewString()
	}
	guard := music.NewAccessGuard([]string{s.root})
	for index, id := range j.req.TrackIDs {
		if ctx.Err() != nil {
			return
		}
		e := s.entries[id]
		if !e.valid(guard) {
			h.failMusicJob(ctx, j, "rescan", "File changed or unavailable. Rescan music")
			return
		}
		if p.Mode != "rename" && e.tags.Codec != "MP3" && e.tags.Codec != "FLAC" && e.tags.Codec != "M4A" {
			h.failMusicJob(ctx, j, "format", "Unsupported tag format")
			return
		}
		item := newMusicItem(e.path, e.tags)
		item.TrackID = id
		var err error
		if j.Online {
			if j.prior != nil && j.prior[index].Match != "failed" && j.prior[index].Match != "incomplete" {
				item = j.prior[index]
			} else if len(j.providers) > 0 {
				item.Candidates, err = music.Matcher{Providers: j.providers}.Match(ctx, e.tags)
				if err != nil {
					item.Warnings = append(item.Warnings, err.Error())
				}
				_, partial := err.(music.PartialError)
				switch {
				case err != nil && len(item.Candidates) > 0:
					item.Match = "partial"
					err = nil
				case partial:
					item.Match = "incomplete"
				case err != nil:
					item.Match = "failed"
				case len(item.Candidates) > 0:
					item.Match = "matched"
				default:
					item.Match = "empty"
				}
			} else {
				item.Match = "unattempted"
			}
		}
		p.Items = append(p.Items, item)
		h.mu.Lock()
		if ctx.Err() != nil {
			h.mu.Unlock()
			return
		}
		if err != nil {
			j.Failed++
			j.Error = err.Error()
			if len(j.Error) > 256 {
				j.Error = j.Error[:256] + "…"
			}
		} else if item.Match == "unattempted" {
			j.Skipped++
		} else {
			j.Succeeded++
		}
		h.mu.Unlock()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil || h.jobs[j.ID] != j || h.scans[s.TargetID].ID != s.ID {
		return
	}
	if !j.Online {
		h.plans[p.ID] = p
	}
	j.prior = nil
	j.result = p
	j.PlanID = p.ID
	j.Status = "succeeded"
}

func (h *MusicHandler) MusicStatus(c *gin.Context) { h.readMusicJob(c, false) }
func (h *MusicHandler) MusicResult(c *gin.Context) { h.readMusicJob(c, true) }
func (h *MusicHandler) readMusicJob(c *gin.Context, result bool) {
	h.mu.Lock()
	j := h.jobs[c.Param("job")]
	if j == nil || time.Now().After(j.expires) {
		if j != nil {
			h.revoke(j)
		}
		h.mu.Unlock()
		response.NotFound(c, "music.rescan", "Task unavailable. Rescan music")
		return
	}
	progress, p, root := j.musicProgress, j.result, h.scans[j.TargetID].root
	h.mu.Unlock()
	if !result {
		response.Success(c, progress)
		return
	}
	t := h.localTarget(c, j.TargetID)
	if t == nil {
		return
	}
	if progress.Status != "succeeded" || t.RootPath != root || (p.Mode != "tags" && !t.RenameEnabled) {
		response.Conflict(c, "music.changed", "Preview unavailable")
		return
	}
	response.Success(c, p)
}
func (h *MusicHandler) CancelMusicJob(c *gin.Context) {
	h.mu.Lock()
	j := h.jobs[c.Param("job")]
	if j != nil {
		if !j.Online {
			for _, other := range h.jobs {
				if other.Online && other.TargetID == j.TargetID {
					h.revoke(other)
				}
			}
			delete(h.plans, j.PlanID)
		}
		h.dropReview(j)
		j.cancel()
		j.Status = "cancelled"
		j.result = musicPlan{}
		j.PlanID = ""
	}
	h.mu.Unlock()
	response.Success(c, gin.H{"cancelled": true})
}

// SelectMusic creates a new single-use plan. Missing choices keep the last
// selection, an explicit empty key restores the original scan tags.
func (h *MusicHandler) SelectMusic(c *gin.Context) {
	var r struct {
		TargetID uint            `json:"target_id"`
		ScanID   string          `json:"scan_id"`
		PlanID   string          `json:"plan_id"`
		Choices  map[uint]string `json:"choices"`
	}
	if !bindJSON(c, &r) {
		return
	}
	t := h.localTarget(c, r.TargetID)
	if t == nil {
		return
	}
	h.mu.Lock()
	j := h.jobs[c.Param("job")]
	p, ok := h.plans[r.PlanID]
	scan := h.scans[r.TargetID]
	valid := func() bool {
		now := time.Now()
		return j != nil && !j.req.Live && h.jobs[j.ID] == j && j.Online && j.Status == "succeeded" &&
			j.PlanID == r.PlanID && j.TargetID == r.TargetID && scan.ID == r.ScanID && p.ScanID == r.ScanID &&
			p.TargetID == r.TargetID && t.RootPath == p.root && (p.Mode == "tags" || t.RenameEnabled) &&
			now.Before(p.ExpiresAt) && now.Before(j.expires) && now.Before(scan.CreatedAt.Add(24*time.Hour))
	}
	if !ok || !valid() {
		h.mu.Unlock()
		response.Conflict(c, "music.preview_expired", "Generate a new preview")
		return
	}
	results := j.result.Items
	h.mu.Unlock()
	if len(r.Choices) == 0 || len(results) != len(p.Items) {
		response.BadRequest(c, "music.selection", "Invalid choices")
		return
	}
	guard := music.NewAccessGuard([]string{p.root})
	p.Items = slices.Clone(p.Items)
	for i, match := range results {
		id := match.TrackID
		e := scan.entries[id]
		if id != p.Items[i].TrackID || !e.valid(guard) {
			response.Conflict(c, "music.rescan", "Rescan music")
			return
		}
		key, changed := r.Choices[id]
		if !changed {
			continue
		}
		delete(r.Choices, id)
		tags := e.tags
		if key != "" {
			index := slices.IndexFunc(match.Candidates, func(c music.Candidate) bool { return c.Key == key })
			if index < 0 {
				response.BadRequest(c, "music.selection", "Invalid candidate")
				return
			}
			cand := match.Candidates[index]
			// The compatibility API has always selected four fields.
			tags = applyCandidate(tags, music.Candidate{Title: cand.Title, Artist: cand.Artist, Album: cand.Album, Year: cand.Year})
		}
		item := newMusicItem(e.path, tags)
		item.TrackID = id
		item.Selected = key
		item.Before = &e.tags
		if p.Mode == "tags" {
			item.Target = e.path
		}
		if _, err := guard.Authorize(item.Target, false); err != nil {
			response.Conflict(c, "music.invalid_plan", "Unsafe destination")
			return
		}
		item.Match = match.Match
		item.Candidates = match.Candidates
		p.Items[i] = item
	}
	if len(r.Choices) > 0 {
		response.BadRequest(c, "music.selection", "Unknown track")
		return
	}
	h.mu.Lock()
	if _, ok = h.plans[r.PlanID]; !ok || !valid() {
		h.mu.Unlock()
		response.Conflict(c, "music.preview_expired", "Generate a new preview")
		return
	}
	delete(h.plans, r.PlanID)
	p.ID = uuid.NewString()
	h.plans[p.ID] = p
	for _, job := range h.jobs {
		if job.PlanID != r.PlanID {
			continue
		}
		job.PlanID = p.ID
		if job.Online {
			job.result.ID = p.ID
		} else {
			job.result = p
		}
	}
	h.mu.Unlock()
	response.Success(c, p)
}
