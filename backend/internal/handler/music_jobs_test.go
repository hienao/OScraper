package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oscraper/config"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/pkg/database"
)

func TestMusicPreviewJobs(t *testing.T) {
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
	started, stopped := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 3 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		if n == 1 {
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-time.After(3 * time.Second):
			}
			return
		}
		fmt.Fprint(w, `{"results":[{"Title":"suggestion"}]}`)
	}))
	defer slow.Close()
	h.providers = []music.Provider{music.HTTPProvider{ProviderName: "fixture", Enabled: true, Endpoint: slow.URL}}
	router := gin.New()
	router.POST("/scans/:id", h.ScanTarget)
	router.POST("/jobs", h.StartMusicJob)
	router.GET("/jobs/:job", h.MusicStatus)
	router.GET("/jobs/:job/result", h.MusicResult)
	router.GET("/jobs/:job/tracks", h.MatchTracks)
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
	const n = 1000
	for i := range n {
		must(os.WriteFile(filepath.Join(root, fmt.Sprintf("%04d.wav", i)), []byte("original"), 0600))
	}
	scanPath := fmt.Sprintf("/scans/%d", target.ID)
	scan := call(scanPath, gin.H{}, 201)
	ids := make([]uint, n)
	for i, v := range scan["tracks"].([]any) {
		ids[i] = uint(v.(map[string]any)["id"].(float64))
	}
	// A fresh walk would include this unauthorized symlink.
	extra := filepath.Join(root, "extra.wav")
	must(os.Symlink(filepath.Join(tmp, "music.db"), extra))
	body := gin.H{"target_id": target.ID, "scan_id": scan["id"], "mode": "rename"}
	for _, bad := range [][]uint{nil, {}, {ids[0], ids[0]}, {999999}} {
		body["track_ids"] = bad
		call("/jobs", body, 400)
	}
	body["track_ids"] = ids
	begin := time.Now()
	job := call("/jobs", body, 202)
	elapsed := time.Since(begin)
	if elapsed > time.Second {
		t.Fatal(elapsed)
	}
	path := "/jobs/" + job["id"].(string)
	status := wait(path, "succeeded")
	raw, _ := json.Marshal(status)
	t.Logf("%d files: POST %s, ready %s, status %d bytes, external calls %d", n, elapsed, time.Since(begin), len(raw), hits.Load())
	if len(raw) > 512 || status["succeeded"] != float64(n) || hits.Load() != 0 {
		t.Fatal(status)
	}
	if len(call(path+"/result", nil, 200)["items"].([]any)) != n {
		t.Fatal("wrong snapshot")
	}
	execute := gin.H{"target_id": target.ID, "confirm": true, "plan_id": status["plan_id"]}
	// A queued large job publishes indexed pages without walking the
	// library or waiting for a provider. Cancelling it must revoke the board.
	for range cap(h.onlineSlots) {
		h.onlineSlots <- struct{}{}
	}
	body["plan_id"] = status["plan_id"]
	body["live"] = true
	large := "/jobs/" + call("/jobs", body, 202)["id"].(string)
	startPage := time.Now()
	uri := large + "/tracks?state=waiting&offset=950&limit=24&plan_id=" + status["plan_id"].(string)
	page := call(uri, nil, 200)
	raw, _ = json.Marshal(page)
	t.Logf("%d tracks, page of 24 near end: %d bytes in %s", n, len(raw), time.Since(startPage))
	if len(raw) > 8192 || len(page["rows"].([]any)) != 24 || page["counts"].(map[string]any)["waiting"] != float64(n) || hits.Load() != 0 {
		t.Fatal(page)
	}
	call(large+"/cancel", gin.H{}, 200)
	call(uri, nil, 409)
	for range cap(h.onlineSlots) {
		<-h.onlineSlots
	}
	delete(body, "live")
	delete(body, "plan_id")
	call(path+"/cancel", gin.H{}, 200)
	call("/execute", execute, 409)
	// Occupy local worker slots so cancellation deterministically wins before publication.
	for range cap(h.localSlots) {
		h.localSlots <- struct{}{}
	}
	active := "/jobs/" + call("/jobs", body, 202)["id"].(string)
	call(active+"/cancel", gin.H{}, 200)
	for range cap(h.localSlots) {
		<-h.localSlots
	}
	wait(active, "cancelled")
	call(active+"/result", nil, 409)
	body["track_ids"] = ids[:1]
	start := func() string { return "/jobs/" + call("/jobs", body, 202)["id"].(string) }
	path = start()
	plan := wait(path, "succeeded")["plan_id"]
	body["plan_id"] = plan
	execute["plan_id"] = plan
	online := start()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no provider request")
	}
	if start() != online {
		t.Fatal("duplicate job")
	}
	call(online+"/cancel", gin.H{}, 200)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("outbound request not cancelled")
	}
	wait(online, "cancelled")
	for range 2 {
		online = start()
		wait(online, "succeeded")
		item := call(online+"/result", nil, 200)["items"].([]any)[0].(map[string]any)
		if item["candidates"].([]any)[0].(map[string]any)["Title"] != "suggestion" {
			t.Fatal(item)
		}
	}
	if hits.Load() != 2 {
		t.Fatal(hits.Load())
	}
	call("/execute", execute, 200)
	call("/execute", execute, 409)
	for _, file := range []string{"0000.wav.oscraper.bak", " -  - 0000.wav", "0001.wav"} {
		b, e := os.ReadFile(filepath.Join(root, file))
		must(e)
		if string(b) != "original" {
			t.Fatal(file)
		}
	}
	if _, e := os.Stat(filepath.Join(root, "0001.wav.oscraper.bak")); !os.IsNotExist(e) {
		t.Fatal("unselected backup")
	}
	delete(body, "plan_id")
	body["track_ids"] = ids[1:2]
	execute["plan_id"] = wait(start(), "succeeded")["plan_id"]
	must(os.WriteFile(filepath.Join(root, "0001.wav"), []byte("changed"), 0600))
	call("/execute", execute, 409)
	wait(start(), "failed")
	must(os.Remove(extra))
	mp3 := filepath.Join(root, "!song.mp3")
	must(os.WriteFile(mp3, nil, 0600))
	must(music.NewWriter().Write(mp3, music.Tags{Title: "Local", Artist: "Fixture"}, nil))
	newScan := call(scanPath, gin.H{}, 201)
	call("/jobs", body, 409)
	body["scan_id"] = newScan["id"]
	for _, raw := range newScan["tracks"].([]any) {
		track := raw.(map[string]any)
		if track["path"] == mp3 {
			body["track_ids"] = []any{track["id"]}
			break
		}
	}
	body["mode"] = "tags"
	execute["plan_id"] = wait(start(), "succeeded")["plan_id"]
	body["plan_id"] = execute["plan_id"]
	failed := wait(start(), "succeeded")
	if failed["failed"] != float64(1) || failed["error"] == nil {
		t.Fatal(failed)
	}
	matched := wait(start(), "succeeded")
	if matched["failed"] != float64(0) || hits.Load() != 4 {
		t.Fatal(matched)
	}
	call("/execute", execute, 200)
	tags, e := music.Parse(mp3)
	must(e)
	if tags.Title != "Local" {
		t.Fatal("candidate written")
	}
	if _, e = os.Stat(mp3 + ".oscraper.bak"); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(filepath.Join(root, "0001.wav")); e != nil || string(b) != "changed" {
		t.Fatal("unselected file modified")
	}
	delete(body, "plan_id")
	h.mu.Lock()
	s := h.scans[target.ID]
	body["scan_id"] = s.ID
	s.CreatedAt = time.Now().Add(-25 * time.Hour)
	h.scans[target.ID] = s
	h.mu.Unlock()
	call("/jobs", body, 409)
	must(db.Model(&target).Update("source_type", "openlist").Error)
	call("/jobs", body, 403)
}
