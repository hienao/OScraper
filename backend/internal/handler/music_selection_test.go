package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oscraper/config"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/pkg/database"
)

func TestMusicSelectionRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "music")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.Mkdir(root, 0700))
	db, err := database.Open(&config.Config{SQLitePath: filepath.Join(tmp, "music.db")})
	must(err)
	sql, _ := db.DB()
	defer sql.Close()
	target := model.ScrapeTarget{Name: "Fixture", LibraryType: "music", SourceType: "local", Enabled: true, RenameEnabled: true, RootPath: root}
	must(db.Create(&target).Error)
	h := NewMusicHandler(db, []string{filepath.Join(tmp, "missing"), root})
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing token")
		}
		if n == 1 {
			if r.URL.Query().Get("title") != "Fur Elise" {
				t.Error("not fixed probe")
			}
		} else if n == 3 {
			w.WriteHeader(504)
			return
		}
		fmt.Fprint(w, `{"results":[{"title":"新曲","artist":"歌手","Year":2021,"ArtworkURL":"private","genre":"wrong"}]}`)
	}))
	defer upstream.Close()
	h.providers = []music.Provider{music.HTTPProvider{ProviderName: "netease", Token: "private", Endpoint: upstream.URL}, music.HTTPProvider{ProviderName: "qqmusic"}}
	router := gin.New()
	router.POST("/scans/:id", h.ScanTarget)
	router.POST("/jobs", h.StartMusicJob)
	router.GET("/jobs/:job", h.MusicStatus)
	router.GET("/jobs/:job/result", h.MusicResult)
	router.POST("/jobs/:job/cancel", h.CancelMusicJob)
	router.POST("/execute", h.Execute)
	router.POST("/jobs/:job/select", h.SelectMusic)
	router.POST("/settings", h.SaveProviders)
	router.GET("/settings", h.Providers)
	router.POST("/test/:name", h.TestProvider)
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
		if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), upstream.URL) {
			t.Fatal("secret leaked")
		}
		var res struct{ Data gin.H }
		must(json.Unmarshal(w.Body.Bytes(), &res))
		return res.Data
	}
	wait := func(path, status string) gin.H {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			data := call(path, nil, 200)
			if data["status"] == status {
				return data
			}
			if data["status"] != "running" {
				t.Fatal(data)
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timeout")
		return nil
	}

	call("/test/qqmusic", gin.H{}, 400)
	call("/test/netease", gin.H{"title": "secret song", "url": "ignored"}, 200)
	call("/settings", gin.H{"providers": []gin.H{{"name": "netease"}, {"name": "netease"}}}, 400)
	call("/settings", gin.H{"providers": []gin.H{{"name": "qqmusic"}, {"name": "netease", "enabled": true}}}, 200)
	if call("/settings", nil, 200)["providers"].([]any)[0].(map[string]any)["name"] != "qqmusic" {
		t.Fatal("order")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg needed for temporary audio")
	}
	for i, ext := range []string{"mp3", "flac", "m4a", "mp3"} {
		file := filepath.Join(root, fmt.Sprintf("%d.%s", i, ext))
		args := []string{"-v", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "0.1", "-metadata", fmt.Sprintf("title=Local%d", i), "-metadata", "artist=Original", "-metadata", "album=Album", "-metadata", "genre=Rock"}
		if ext == "m4a" {
			args = append(args, "-movflags", "+faststart")
		}
		if out, err := exec.Command("ffmpeg", append(args, file)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	untouched := filepath.Join(root, "3.mp3")
	original, err := os.ReadFile(untouched)
	must(err)
	scan := call(fmt.Sprintf("/scans/%d", target.ID), gin.H{}, 201)
	var ids []uint
	for i, v := range scan["tracks"].([]any)[:3] {
		track := v.(map[string]any)
		if track["title"] != fmt.Sprintf("Local%d", i) || track["album"] != "Album" {
			t.Fatal(track)
		}
		ids = append(ids, uint(track["id"].(float64)))
	}
	body := gin.H{"target_id": target.ID, "scan_id": scan["id"], "mode": "tags_and_rename", "track_ids": ids}
	start := func() string { return "/jobs/" + call("/jobs", body, 202)["id"].(string) }
	plan := wait(start(), "succeeded")["plan_id"]
	if hits.Load() != 1 {
		t.Fatal("local network")
	}
	body["plan_id"] = plan
	online := start()
	if wait(online, "succeeded")["failed"] != float64(1) {
		t.Fatal("failure count")
	}
	items := func(path string) []any { return call(path+"/result", nil, 200)["items"].([]any) }
	key := func(v any) string {
		return v.(map[string]any)["candidates"].([]any)[0].(map[string]any)["key"].(string)
	}
	first := key(items(online)[0])
	body["retry_job"] = online[len("/jobs/"):]
	for range cap(h.onlineSlots) {
		h.onlineSlots <- struct{}{}
	}
	retry := start()
	if start() != retry {
		t.Fatal("duplicate retry")
	}
	for range cap(h.onlineSlots) {
		<-h.onlineSlots
	}
	wait(retry, "succeeded")
	matches := items(retry)
	if hits.Load() != 5 || first != key(matches[0]) {
		t.Fatal("retried successes")
	}
	choose := gin.H{"target_id": target.ID, "scan_id": scan["id"], "plan_id": plan, "choices": map[uint]string{ids[1]: first}}
	path := retry + "/select"
	call(path, choose, 400)
	choose["choices"] = map[uint]string{ids[0]: first, ids[1]: key(matches[1]), ids[2]: key(matches[2])}
	choose["scan_id"] = "invalid"
	call(path, choose, 409)
	choose["scan_id"] = scan["id"]
	h.mu.Lock()
	j := h.jobs[retry[len("/jobs/"):]]
	expires := j.expires
	j.expires = time.Now().Add(-time.Second)
	h.mu.Unlock()
	call(path, choose, 409)
	h.mu.Lock()
	j.expires = expires
	h.mu.Unlock()
	next := call(path, choose, 200)
	choose["plan_id"] = next["id"]
	choose["choices"] = map[uint]string{ids[0]: ""}
	restored := call(path, choose, 200)
	if restored["items"].([]any)[0].(map[string]any)["tags"].(map[string]any)["Title"] != "Local0" {
		t.Fatal("not restored")
	}
	choose["plan_id"] = restored["id"]
	choose["choices"] = map[uint]string{ids[0]: first}
	next = call(path, choose, 200)
	call(path, choose, 409)
	execute := gin.H{"target_id": target.ID, "plan_id": plan, "confirm": true}
	call("/execute", execute, 409)
	execute["plan_id"] = next["id"]
	execute["confirm"] = false
	call("/execute", execute, 400)
	execute["confirm"] = true
	call("/execute", execute, 200)
	for _, v := range next["items"].([]any) {
		item := v.(map[string]any)
		file := item["target"].(string)
		tags, err := music.Parse(file)
		must(err)
		if tags.Title != "新曲" || tags.Artist != "歌手" || tags.Album != "Album" || tags.Genre != "Rock" || tags.Year != 2021 {
			t.Fatal(tags)
		}
		if _, err := os.Stat(item["source"].(string) + ".oscraper.bak"); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("ffmpeg", "-v", "error", "-i", file, "-f", "null", "-").CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("%v %s", err, out)
		}
	}
	after, err := os.ReadFile(untouched)
	must(err)
	if !bytes.Equal(original, after) {
		t.Fatal("unselected file changed")
	}
}

func TestMusicSavedOrderUpgrade(t *testing.T) {
	t.Setenv("MUSIC_NETEASE_URL", "")
	t.Setenv("MUSIC_QQMUSIC_URL", "")
	db, err := database.Open(&config.Config{SQLitePath: filepath.Join(t.TempDir(), "sources.db")})
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	h := NewMusicHandler(db, nil)
	status, enabled, err := h.sources()
	if err != nil || len(enabled) != 4 || enabled[0].Name() != "netease" || !status[0].Builtin {
		t.Fatal(status, err)
	}
	old := `[{"name":"musicbrainz","enabled":true},{"name":"netease","enabled":false},{"name":"itunes","enabled":true}]`
	if err := db.Save(&model.SystemSetting{Key: sourcesKey, Value: old}).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSIC_NETEASE_URL", "https://metadata.example.org/search")
	h = NewMusicHandler(db, nil)
	status, enabled, err = h.sources()
	if err != nil || len(status) != 4 || status[1].Name != "netease" || status[1].Builtin || !status[1].Configured || status[1].Enabled || status[3].Enabled || len(enabled) != 2 || enabled[0].Name() != "musicbrainz" || enabled[1].Name() != "itunes" {
		t.Fatal(status, err)
	}
}
