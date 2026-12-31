package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oscraper/config"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/pkg/database"
)

type slowCatalog struct {
	calls            sync.Map
	blocked, release chan struct{}
}

func (*slowCatalog) Name() string { return "fixture" }
func (p *slowCatalog) Search(ctx context.Context, t music.Tags) ([]music.Candidate, error) {
	_, repeat := p.calls.LoadOrStore(t.Title, true)
	switch t.Title {
	case "Track3", "Track4":
		if !repeat {
			return nil, errors.New("HTTP 503")
		}
	case "Track5":
		return nil, nil
	case "Track6":
		if !repeat {
			close(p.blocked)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.release:
			}
		}
	default:
		if repeat {
			return nil, errors.New("duplicate lookup")
		}
	}
	return []music.Candidate{{ID: "42", Title: t.Title, Artist: "Fixture", Album: "Studio", Duration: 35, Year: 2022, AlbumArtist: "Band", Genre: "Jazz", TrackNumber: 9, DiscNumber: 2}}, nil
}

func TestLiveMusic(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool)
		}
	}
	if protocols, _ := exec.Command("ffprobe", "-v", "error", "-protocols").Output(); !bytes.Contains(protocols, []byte("  fd")) {
		t.Skip("ffprobe without fd")
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "audio")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(root, 0700))
	db, err := database.Open(&config.Config{SQLitePath: filepath.Join(tmp, "live.db")})
	must(err)
	sql, _ := db.DB()
	defer sql.Close()
	target := model.ScrapeTarget{Name: "Live", LibraryType: "music", SourceType: "local", Enabled: true, RootPath: root}
	must(db.Create(&target).Error)
	h := NewMusicHandler(db, []string{root})
	provider := &slowCatalog{blocked: make(chan struct{}), release: make(chan struct{})}
	h.providers = []music.Provider{provider}
	var files []string
	var originals [][]byte
	for i, ext := range []string{"flac", "mp3", "m4a", "mp3", "flac", "m4a", "flac", "flac"} {
		file := filepath.Join(root, fmt.Sprintf("%d.%s", i, ext))
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "35", "-metadata", fmt.Sprintf("title=Track%d", i), "-metadata", "artist=Fixture", "-metadata", "track=1/12", "-metadata", "disc=1/3", file).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		files = append(files, file)
		original, err := os.ReadFile(file)
		must(err)
		originals = append(originals, original)
	}
	router := gin.New()
	router.POST("/scans/:id", h.ScanTarget)
	router.POST("/jobs", h.StartMusicJob)
	router.GET("/jobs/:job", h.MusicStatus)
	router.GET("/jobs/:job/tracks", h.MatchTracks)
	router.GET("/jobs/:job/tracks/:track", h.MatchTrack)
	router.POST("/jobs/:job/draft", h.MatchDraft)
	router.POST("/jobs/:job/retry", h.RetryMatches)
	router.POST("/jobs/:job/review", h.ReviewMatches)
	router.POST("/jobs/:job/cancel", h.CancelMusicJob)
	router.POST("/execute", h.Execute)
	call := func(path string, body gin.H, status int) gin.H {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		var res struct{ Data gin.H }
		must(json.Unmarshal(w.Body.Bytes(), &res))
		return res.Data
	}
	wait := func(path string) gin.H {
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
			data := call(path, nil, 200)
			if data["status"] == "succeeded" {
				return data
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timeout")
		return nil
	}
	scan := call(fmt.Sprintf("/scans/%d", target.ID), gin.H{}, 201)
	var ids []uint
	for _, v := range scan["tracks"].([]any) {
		ids = append(ids, uint(v.(map[string]any)["id"].(float64)))
	}
	req := gin.H{"scan_id": scan["id"], "target_id": target.ID, "track_ids": ids, "mode": "tags"}
	local := "/jobs/" + call("/jobs", req, 202)["id"].(string)
	plan := wait(local)["plan_id"].(string)
	req["plan_id"] = plan
	req["live"] = true
	job := "/jobs/" + call("/jobs", req, 202)["id"].(string)
	select {
	case <-provider.blocked:
	case <-time.After(8 * time.Second):
		t.Fatal("slow source not reached")
	}
	page := job + "/tracks?plan_id=" + plan
	call(page+"&limit=101", nil, 400)
	call(page+"&state=bad", nil, 400)
	call(job+"/tracks?plan_id=wrong", nil, 409)
	first := call(page+"&state=matched&offset=1&limit=1", nil, 200)
	counts := first["counts"].(map[string]any)
	t.Logf("before completion %v", counts)
	if len(first["rows"].([]any)) != 1 || first["chosen"] != float64(0) || counts["matched"] != float64(3) || counts["failed"] != float64(2) || counts["matching"] != float64(1) || counts["empty"] != float64(1) || counts["waiting"] != float64(1) {
		t.Fatal(first)
	}
	detail := func(i int) map[string]any {
		return call(fmt.Sprintf("%s/tracks/%d?plan_id=%s", job, ids[i], plan), nil, 200)["item"].(map[string]any)
	}
	key := func(i int) string { return detail(i)["candidates"].([]any)[0].(map[string]any)["key"].(string) }
	firstKey := key(0)
	if detail(0)["tags"].(map[string]any)["BitDepth"] == float64(0) {
		t.Fatal(detail(0))
	}
	rev := 0
	edit := func(op string, fields gin.H, status int) gin.H {
		fields["target_id"] = target.ID
		fields["plan_id"] = plan
		fields["scan_id"] = scan["id"]
		fields["revision"] = rev
		result := call(job+"/"+op, fields, status)
		if status < 300 && op != "review" {
			rev++
		}
		return result
	}
	execute := func(id any, confirm bool, status int) {
		call("/execute", gin.H{"target_id": target.ID, "plan_id": id, "confirm": confirm}, status)
	}
	execute(plan, true, 409)
	edit("draft", gin.H{"track_id": ids[1], "key": firstKey}, 400)
	edit("draft", gin.H{"track_id": ids[0], "key": firstKey}, 200)
	edit("draft", gin.H{"track_id": ids[7], "key": ""}, 400)
	edit("draft", gin.H{"auto": true}, 200)
	if got := call(page, nil, 200); got["automatic"] != float64(2) {
		t.Fatal(got, detail(1), detail(2))
	}
	edit("review", gin.H{}, 409)
	edit("retry", gin.H{"track_id": ids[0]}, 400)
	edit("retry", gin.H{"track_id": ids[3]}, 202)
	rev--
	edit("draft", gin.H{"auto": false}, 409)
	rev++
	if got := call(page+"&state=failed", nil, 200); len(got["rows"].([]any)) != 1 || !strings.Contains(got["rows"].([]any)[0].(map[string]any)["problem"].(string), "503") {
		t.Fatal(got)
	}
	close(provider.release)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			for range 12 {
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest("GET", page, nil))
				if w.Code != 200 {
					t.Error(w.Code)
				}
			}
		})
	}
	wg.Wait()
	if got := wait(job); got["failed"] != float64(1) {
		t.Fatal(got)
	}
	edit("retry", gin.H{}, 202)
	if got := wait(job); got["failed"] != float64(0) || key(0) != firstKey {
		t.Fatal(got)
	}
	if got := call(page, nil, 200); got["automatic"] != float64(6) {
		t.Fatal(got)
	}
	edit("draft", gin.H{"auto": false}, 200)
	if got := call(page, nil, 200); got["chosen"] != float64(1) {
		t.Fatal(got)
	}
	stale := edit("review", gin.H{}, 200)
	edit("draft", gin.H{"track_id": ids[7], "key": ""}, 200)
	execute(stale["id"], true, 409)
	edit("draft", gin.H{"auto": true}, 200)
	if got := call(page, nil, 200); got["automatic"] != float64(5) {
		t.Fatal(got)
	}
	edit("draft", gin.H{"auto": false}, 200)
	for _, i := range []int{1, 2} {
		edit("draft", gin.H{"track_id": ids[i], "key": key(i)}, 200)
	}
	review := edit("review", gin.H{}, 200)
	if len(review["items"].([]any)) != 3 {
		t.Fatal(review)
	}
	execute(review["id"], false, 400)
	must(db.Model(&target).Update("enabled", false).Error)
	execute(review["id"], true, 409)
	must(db.Model(&target).Update("enabled", true).Error)
	for i, f := range files {
		b, err := os.ReadFile(f)
		must(err)
		if !bytes.Equal(b, originals[i]) {
			t.Fatal("premature write")
		}
	}
	execute(review["id"], true, 200)
	execute(review["id"], true, 409)
	for i, f := range files {
		backup, err := os.ReadFile(f + ".oscraper.bak")
		if i < 3 {
			must(err)
			if !bytes.Equal(backup, originals[i]) {
				t.Fatal("bad backup")
			}
			tags, err := music.Parse(f)
			must(err)
			if tags.Album != "Studio" || tags.Year != 2022 || tags.AlbumArtist != "Band" || tags.Genre != "Jazz" || tags.TrackNumber != 9 || tags.DiscNumber != 2 {
				t.Fatal(tags)
			}
			t.Logf("read back %s %s %s %s %d/%d", tags.Codec, tags.Album, tags.AlbumArtist, tags.Genre, tags.TrackNumber, tags.DiscNumber)
		} else {
			if !os.IsNotExist(err) {
				t.Fatal("unexpected backup")
			}
			b, err := os.ReadFile(f)
			must(err)
			if !bytes.Equal(b, originals[i]) {
				t.Fatal("unchosen modified")
			}
		}
	}
}
