package handler

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"oscraper/internal/music"
	"oscraper/pkg/response"
)

// Indexes are positions in the immutable, sorted request. Under h.mu, each
// position belongs to exactly one bucket. Polls copy at most one page.
type matchBoard struct {
	buckets           map[string][]int
	rows              []matchRow
	manual            map[int]string // empty means explicitly keep local, even after enabling auto
	auto              bool
	chosen, automatic int
	revision          uint64 // user edits only, independent of worker progress
	review            string
}

type matchRow struct {
	ID       uint   `json:"track_id"`
	Name     string `json:"name"`
	Artist   string `json:"artist"`
	State    string `json:"state"`
	Source   string `json:"source"`
	Count    int    `json:"count"`
	Problem  string `json:"problem,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Decision string `json:"decision,omitempty"`
	Selected string `json:"selected,omitempty"`
}

func (j *musicJob) initBoard(p musicPlan) {
	j.matchBoard = &matchBoard{buckets: map[string][]int{"matched": nil, "empty": nil, "failed": nil, "matching": nil, "waiting": nil}, rows: make([]matchRow, j.Total), manual: make(map[int]string)}
	j.result = p
	j.result.Items = make([]musicPlanItem, j.Total)
	for i, item := range p.Items {
		j.buckets["waiting"] = append(j.buckets["waiting"], i)
		j.rows[i] = matchRow{ID: item.TrackID, Name: filepath.Base(item.Source), Artist: item.Tags.Artist, State: "waiting"}
	}
}

func (h *MusicHandler) dropReview(j *musicJob) {
	if j.matchBoard != nil && j.review != "" {
		delete(h.plans, j.review)
		j.review = ""
	}
}

func (j *musicJob) decide(i int) {
	row := &j.rows[i]
	if row.Selected != "" {
		j.chosen--
	}
	if row.Decision == "auto" {
		j.automatic--
	}
	row.Selected, row.Decision = "", ""
	if key, ok := j.manual[i]; ok {
		row.Selected, row.Decision = key, "manual"
		if key == "" {
			row.Decision = "keep"
		}
	} else if j.auto && row.Reason == "eligible" {
		row.Selected, row.Decision = j.result.Items[i].Candidates[0].Key, "auto"
		j.automatic++
	}
	if row.Selected != "" {
		j.chosen++
	}
}

func (h *MusicHandler) runBoard(ctx context.Context, j *musicJob, s musicScan) {
	guard := music.NewAccessGuard([]string{s.root})
	for {
		h.mu.Lock()
		if ctx.Err() != nil {
			h.mu.Unlock()
			return
		}
		waiting := j.buckets["waiting"]
		if len(waiting) == 0 {
			j.Status = "succeeded"
			j.Version++
			h.mu.Unlock()
			return
		}
		i := waiting[0]
		e := s.entries[j.req.TrackIDs[i]]
		j.buckets["waiting"] = waiting[1:]
		j.buckets["matching"] = []int{i}
		row := &j.rows[i]
		row.State = "matching"
		if len(j.providers) > 0 {
			row.Source = j.providers[0].Name()
		}
		j.Version++
		providers := j.providers
		h.mu.Unlock()
		if !e.valid(guard) {
			h.failMusicJob(ctx, j, "rescan", "File changed or unavailable. Rescan music")
			return
		}
		item := newMusicItem(e.path, e.tags)
		item.TrackID = j.req.TrackIDs[i]
		var err error
		var tried []string
		item.Candidates, err = (music.Matcher{Providers: providers}).MatchWithSource(ctx, e.tags, func(name string) {
			tried = append(tried, name)
			h.mu.Lock()
			defer h.mu.Unlock()
			if ctx.Err() == nil && row.Source != name {
				row.Source = name
				j.Version++
			}
		})
		if ctx.Err() != nil {
			return
		}
		problem, reason, state := "", "", "empty"
		if err != nil {
			problem = err.Error()
			item.Warnings = append(item.Warnings, problem)
		}
		switch {
		case len(providers) == 0:
			item.Match = "unattempted"
		case len(item.Candidates) > 0:
			state = "matched"
			item.Match = "matched"
			if err != nil {
				item.Match = "partial"
			}
			// Only a unique hit can need audio evidence before someone opens it.
			if len(item.Candidates) == 1 && item.Candidates[0].Duration > 0 && err == nil {
				item.Tags = e.audio()
			}
			reason = music.Recommendation(item.Tags, filepath.Base(e.path), item.Candidates, err == nil)
		case err != nil:
			state = "failed"
			item.Match = "failed"
			if _, partial := err.(music.PartialError); partial {
				item.Match = "incomplete"
			}
		default:
			item.Match = "empty"
		}
		h.mu.Lock()
		if ctx.Err() != nil {
			h.mu.Unlock()
			return
		}
		j.buckets["matching"] = nil
		j.buckets[state] = append(j.buckets[state], i)
		row.State, row.Count, row.Reason, row.Problem = state, len(item.Candidates), reason, problem
		row.Source = strings.Join(tried, ",")
		switch {
		case state == "failed":
			j.Failed++
			j.Error = problem[:min(len(problem), 256)]
		case item.Match == "unattempted":
			j.Skipped++
		default:
			j.Succeeded++
		}
		j.result.Items[i] = item
		j.decide(i)
		j.Version++
		h.mu.Unlock()
	}
}

// Resolve the original target before locking, then recheck the full binding.
// The caller releases h.mu on success. No filesystem or DB I/O under the lock.
func (h *MusicHandler) lockBoard(c *gin.Context, plan string) (*musicJob, musicScan) {
	h.mu.Lock()
	j := h.jobs[c.Param("job")]
	h.mu.Unlock()
	if j == nil || !j.req.Live {
		response.NotFound(c, "music.rescan", "Matching job unavailable")
		return nil, musicScan{}
	}
	t := h.localTarget(c, j.TargetID)
	if t == nil {
		return nil, musicScan{}
	}
	h.mu.Lock()
	s := h.scans[j.TargetID]
	p, ok := h.plans[plan]
	now := time.Now()
	if h.jobs[j.ID] != j || !ok || j.PlanID != plan || p.TargetID != t.ID || p.ScanID != s.ID || j.ScanID != s.ID ||
		t.RootPath != s.root || p.root != s.root || (p.Mode != "tags" && !t.RenameEnabled) ||
		!now.Before(j.expires) || !now.Before(p.ExpiresAt) || (j.Status != "running" && j.Status != "succeeded") {
		h.mu.Unlock()
		response.Conflict(c, "music.preview_expired", "Generate a new preview")
		return nil, musicScan{}
	}
	return j, s
}

func (h *MusicHandler) MatchTracks(c *gin.Context) {
	offset, e := strconv.Atoi(c.DefaultQuery("offset", "0"))
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "30"))
	filter := c.DefaultQuery("state", "all")
	if e != nil || err != nil || offset < 0 || limit < 1 || limit > 100 {
		response.BadRequest(c, "music.selection", "Invalid page")
		return
	}
	j, _ := h.lockBoard(c, c.Query("plan_id"))
	if j == nil {
		return
	}
	indexes, ok := j.buckets[filter]
	size := len(indexes)
	if filter == "all" {
		size = j.Total
	} else if !ok {
		h.mu.Unlock()
		response.BadRequest(c, "music.selection", "Invalid filter")
		return
	}
	counts := map[string]int{"all": j.Total}
	for state, ids := range j.buckets {
		counts[state] = len(ids)
	}
	rows := make([]matchRow, 0, limit)
	for n := offset; n < size && len(rows) < limit; n++ {
		i := n
		if filter != "all" {
			i = indexes[n]
		}
		rows = append(rows, j.rows[i])
	}
	result := gin.H{
		"progress": j.musicProgress, "revision": j.revision, "counts": counts, "rows": rows,
		"chosen": j.chosen, "auto": j.auto, "automatic": j.automatic, "state": filter, "offset": offset,
	}
	h.mu.Unlock()
	response.Success(c, result)
}

func (h *MusicHandler) MatchTrack(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("track"), 10, 64)
	j, s := h.lockBoard(c, c.Query("plan_id"))
	if j == nil {
		return
	}
	i, ok := slices.BinarySearch(j.req.TrackIDs, uint(id))
	if err != nil || !ok {
		h.mu.Unlock()
		response.BadRequest(c, "music.selection", "Unknown track")
		return
	}
	entry := s.entries[uint(id)]
	h.mu.Unlock()
	if !entry.valid(music.NewAccessGuard([]string{s.root})) {
		response.Conflict(c, "music.rescan", "File changed")
		return
	}
	tags := entry.audio()
	current, _ := h.lockBoard(c, c.Query("plan_id"))
	if current == nil {
		return
	}
	row, item, progress := current.rows[i], current.result.Items[i], current.musicProgress
	h.mu.Unlock()
	item.TrackID = row.ID
	item.Source = entry.path
	item.Tags = tags
	response.Success(c, gin.H{"progress": progress, "row": row, "item": item})
}

type boardEdit struct {
	TargetID uint    `json:"target_id"`
	ScanID   string  `json:"scan_id"`
	PlanID   string  `json:"plan_id"`
	Revision *uint64 `json:"revision"`
	TrackID  *uint   `json:"track_id"`
	Key      *string `json:"key"`
	Auto     *bool   `json:"auto"`
}

func (h *MusicHandler) edit(c *gin.Context) (*musicJob, musicScan, boardEdit) {
	var r boardEdit
	if !bindJSON(c, &r) {
		return nil, musicScan{}, r
	}
	j, s := h.lockBoard(c, r.PlanID)
	if j != nil && (r.TargetID != j.TargetID || r.ScanID != s.ID || r.Revision == nil || *r.Revision != j.revision) {
		h.mu.Unlock()
		response.Conflict(c, "music.changed", "Selection changed. Refresh matches")
		return nil, s, r
	}
	return j, s, r
}

func (h *MusicHandler) MatchDraft(c *gin.Context) {
	j, _, r := h.edit(c)
	if j == nil {
		return
	}
	switch {
	case r.Auto != nil && r.TrackID == nil && r.Key == nil:
		j.auto = *r.Auto
		for i := range j.rows {
			j.decide(i)
		}
	case r.Auto == nil && r.TrackID != nil && r.Key != nil:
		i, ok := slices.BinarySearch(j.req.TrackIDs, *r.TrackID)
		if !ok || j.rows[i].State != "matched" || *r.Key != "" && !slices.ContainsFunc(j.result.Items[i].Candidates, func(c music.Candidate) bool { return c.Key == *r.Key }) {
			h.mu.Unlock()
			response.BadRequest(c, "music.selection", "Invalid candidate")
			return
		}
		j.manual[i] = *r.Key
		j.decide(i)
	default:
		h.mu.Unlock()
		response.BadRequest(c, "music.selection", "Invalid decision")
		return
	}
	h.dropReview(j)
	j.revision++
	j.Version++
	progress := j.musicProgress
	h.mu.Unlock()
	response.Success(c, progress)
}

func (h *MusicHandler) RetryMatches(c *gin.Context) {
	_, providers, err := h.sources()
	if err != nil {
		response.Internal(c, "music.settings", "Cannot load music settings")
		return
	}
	j, s, r := h.edit(c)
	if j == nil {
		return
	}
	failed := j.buckets["failed"]
	if len(failed) == 0 || r.Auto != nil || r.Key != nil {
		h.mu.Unlock()
		response.Conflict(c, "music.retry", "No failed tracks")
		return
	}
	retry := failed
	if r.TrackID != nil {
		pos := slices.IndexFunc(failed, func(i int) bool { return j.rows[i].ID == *r.TrackID })
		if pos < 0 {
			h.mu.Unlock()
			response.BadRequest(c, "music.retry", "Not a failed track")
			return
		}
		retry = []int{failed[pos]}
		failed = slices.Delete(failed, pos, pos+1)
	} else {
		failed = nil
	}
	j.buckets["failed"] = failed
	j.Failed = len(failed)
	j.Error = ""
	if len(failed) > 0 {
		errText := j.rows[failed[0]].Problem
		j.Error = errText[:min(len(errText), 256)]
	}
	h.dropReview(j)
	j.revision++
	j.Version++
	restart := j.Status == "succeeded"
	if restart {
		// A legacy /result response may still be encoding the previous slice.
		j.result.Items = slices.Clone(j.result.Items)
		j.providers = providers
	}
	for _, i := range retry {
		row := &j.rows[i]
		row.State, row.Source, row.Problem = "waiting", "", ""
		j.result.Items[i] = musicPlanItem{}
	}
	j.buckets["waiting"] = append(j.buckets["waiting"], retry...)
	if restart {
		ctx, cancel := context.WithDeadline(context.Background(), j.expires)
		j.cancel = cancel
		j.Status = "running"
		go h.runMusic(ctx, j, s)
	}
	progress := j.musicProgress
	h.mu.Unlock()
	response.Accepted(c, progress)
}

func applyCandidate(t music.Tags, c music.Candidate) music.Tags {
	t.Title = c.Title
	if c.Year > 0 {
		t.Year = c.Year
	}
	if c.Artist != "" {
		t.Artist = c.Artist
	}
	if c.Album != "" {
		t.Album = c.Album
	}
	if c.AlbumArtist != "" {
		t.AlbumArtist = c.AlbumArtist
	}
	if c.Genre != "" {
		t.Genre = c.Genre
	}
	if c.TrackNumber > 0 {
		t.TrackNumber = c.TrackNumber
	}
	if c.DiscNumber > 0 {
		t.DiscNumber = c.DiscNumber
	}
	return t
}

func (h *MusicHandler) ReviewMatches(c *gin.Context) {
	j, s, r := h.edit(c)
	if j == nil {
		return
	}
	if j.Status != "succeeded" || j.chosen == 0 || r.TrackID != nil || r.Key != nil || r.Auto != nil {
		h.mu.Unlock()
		response.Conflict(c, "music.selection", "Finish matching and select tracks first")
		return
	}
	p := h.plans[j.PlanID]
	p.ID = uuid.NewString()
	p.ReviewJob, p.BasePlanID, p.Revision = j.ID, j.PlanID, j.revision
	p.Items = make([]musicPlanItem, 0, j.chosen)
	for i, row := range j.rows {
		if row.Selected == "" {
			continue
		}
		item := j.result.Items[i]
		item.Selected = row.Selected
		p.Items = append(p.Items, item)
	}
	h.mu.Unlock()
	guard := music.NewAccessGuard([]string{s.root})
	for i, m := range p.Items {
		entry := s.entries[m.TrackID]
		index := slices.IndexFunc(m.Candidates, func(c music.Candidate) bool { return c.Key == m.Selected })
		if index < 0 || !entry.valid(guard) {
			response.Conflict(c, "music.rescan", "File changed or invalid candidate")
			return
		}
		cand := m.Candidates[index]
		item := newMusicItem(entry.path, applyCandidate(entry.tags, cand))
		item.TrackID, item.Before, item.Selected, item.Candidates = m.TrackID, &entry.tags, m.Selected, []music.Candidate{cand}
		if p.Mode == "tags" {
			item.Target = item.Source
		}
		if _, err := guard.Authorize(item.Target, false); err != nil {
			response.Conflict(c, "music.invalid_plan", "Unsafe destination")
			return
		}
		p.Items[i] = item
	}
	current, _ := h.lockBoard(c, r.PlanID)
	if current == nil {
		return
	}
	if current != j || j.revision != *r.Revision || j.Status != "succeeded" {
		h.mu.Unlock()
		response.Conflict(c, "music.changed", "Selection changed")
		return
	}
	h.dropReview(j)
	j.review = p.ID
	h.plans[p.ID] = p
	h.mu.Unlock()
	response.Success(c, p)
}
