package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"oscraper/config"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/internal/service"
	"oscraper/pkg/database"
)

func TestLocalMusicTargetLifecycle(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "music")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "sample.mp3")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := music.NewWriter().Write(file, music.Tags{Artist: "Fixture", Title: "Sample", Album: "Test"}, nil); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(&config.Config{SQLitePath: filepath.Join(tmp, "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	serviceTargets := service.NewTargetService(db, nil, nil, filepath.Join(tmp, "media"))
	roots := []string{filepath.Join(tmp, "missing"), root}
	serviceTargets.SetMusicRoots(roots)
	targets := NewTargetHandler(serviceTargets)
	h := NewMusicHandler(db, roots)
	h.providers = nil // no network
	r := gin.New()
	r.GET("/tree", targets.BrowseLocal)
	r.GET("/status", targets.LocalStatus)
	r.POST("/targets", targets.Create)
	r.DELETE("/targets/:id", targets.Delete)
	r.POST("/targets/:id/scans", h.ScanTarget)
	r.GET("/targets/:id/scans", h.GetScan)
	r.POST("/preview", h.Preview)
	r.POST("/execute", h.Execute)
	call := func(method, path string, body gin.H, status int) gin.H {
		t.Helper()
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var result struct{ Data gin.H }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	if len(call("GET", "/status", nil, 200)["music_roots"].([]any)) != 2 {
		t.Fatal("missing music roots")
	}
	query := "&root=" + url.QueryEscape(root) + "&path=" + url.QueryEscape(root)
	call("GET", "/tree?library_type=movie"+query, nil, 403)
	level := call("GET", "/tree?library_type=music"+query, nil, 200)
	if level["root_path"] != root || level["path"] != root {
		t.Fatal(level)
	}
	input := gin.H{"name": "Music", "source_type": "local", "library_type": "music", "root_path": tmp, "enabled": true, "rename_enabled": true}
	call("POST", "/targets", input, 403)
	input["root_path"] = root
	id := call("POST", "/targets", input, 201)["id"]
	path := fmt.Sprintf("/targets/%.0f", id)
	for range 2 {
		scan := call("POST", path+"/scans", nil, 201)
		if scan["status"] != "succeeded" || len(scan["tracks"].([]any)) != 1 || scan["target_id"] != id {
			t.Fatal(scan)
		}
		if call("GET", path+"/scans", nil, 200)["id"] != scan["id"] {
			t.Fatal("scan not restored")
		}
	}
	var count int64
	check := func(want int64) {
		t.Helper()
		if err := db.Model(&model.MusicTrack{}).Where("target_id = ?", id).Count(&count).Error; err != nil || count != want {
			t.Fatal(count, err)
		}
	}
	check(1)
	call("POST", "/preview", gin.H{"target_id": id, "paths": []string{tmp}}, 400)
	plan := call("POST", "/preview", gin.H{"target_id": id, "mode": "tags_and_rename"}, 200)
	if plan["target_id"] != id || len(plan["items"].([]any)) != 1 {
		t.Fatal(plan)
	}
	exec := gin.H{"plan_id": plan["id"], "target_id": id}
	call("POST", "/execute", exec, 400)
	exec["confirm"] = true
	exec["target_id"] = 999
	call("POST", "/execute", exec, 409)
	exec["target_id"] = id
	call("POST", "/execute", exec, 200)
	call("POST", "/execute", exec, 409)
	dest := filepath.Join(root, "Fixture - Test - Sample.mp3")
	tags, err := music.Parse(dest)
	if err != nil || tags.Artist != "Fixture" || tags.Title != "Sample" {
		t.Fatal(tags, err)
	}
	call("POST", "/preview", gin.H{"paths": []string{dest}, "mode": "tags"}, 200)
	call("DELETE", path, nil, 200)
	check(0)
	call("GET", path+"/scans", nil, 404)
}
