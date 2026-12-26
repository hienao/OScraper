package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"oscraper/internal/model"
	"oscraper/internal/openlist"
	"oscraper/pkg/cryptoutil"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type stubDirectoryBrowser struct {
	entries []openlist.DirectoryEntry
	err     error
}

func TestLocalTargetDoesNotRequireConnectionAndRejectsOverlappingRoots(t *testing.T) {
	targetService, _ := newTargetTestService(t)
	localRoot := t.TempDir()
	movies := filepath.Join(localRoot, "movies")
	if err := os.MkdirAll(filepath.Join(movies, "action"), 0o755); err != nil {
		t.Fatal(err)
	}
	targetService.local = newLocalStorage(localRoot)
	target, err := targetService.Create(context.Background(), 1, SaveTargetCommand{
		SourceType: "local", Name: "Local movies", RootPath: filepath.ToSlash(movies), LibraryType: "movie", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if target.SourceType != "local" || target.ConnectionID != nil {
		t.Fatalf("unexpected local target: %#v", target)
	}
	_, err = targetService.Create(context.Background(), 1, SaveTargetCommand{
		SourceType: "local", Name: "Overlapping", RootPath: filepath.ToSlash(filepath.Join(movies, "action")), LibraryType: "movie", Enabled: true,
	})
	if err == nil {
		t.Fatal("expected overlapping local target to fail")
	}
	serviceError, ok := err.(*Error)
	if !ok || serviceError.Code != "target.local_root_overlap" {
		t.Fatalf("unexpected overlap error: %#v", err)
	}
}

func (s stubDirectoryBrowser) ListDirectory(context.Context, string, string, string, bool) ([]openlist.DirectoryEntry, error) {
	return s.entries, s.err
}

func newTargetTestService(t *testing.T) (*TargetService, *gorm.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:target-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.OpenListConnection{}, &model.ScrapeTarget{}, &model.ScanRun{}, &model.MediaCandidate{}, &model.ScrapePreview{}, &model.ScrapeJob{}, &model.ScrapeJobOperation{}, &model.ScrapeBatchRun{}, &model.ScrapeBatchItem{}, &model.AdminAuditLog{}); err != nil {
		t.Fatal(err)
	}
	cipher, err := cryptoutil.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cipher.Encrypt("token")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.OpenListConnection{Name: "Home", BaseURL: "http://openlist.example", BasePath: "/media", EncryptedToken: encrypted, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	service := NewTargetService(db, cipher, stubDirectoryBrowser{entries: []openlist.DirectoryEntry{{Name: "Movies", Path: "/media/Movies", IsDir: true}}})
	return service, db
}

func TestTargetCreateValidatesAccountBoundary(t *testing.T) {
	targetService, _ := newTargetTestService(t)
	_, err := targetService.Create(context.Background(), 1, SaveTargetCommand{ConnectionID: 1, Name: "Escape", RootPath: "/media-old", LibraryType: "movie", Enabled: true})
	if err == nil {
		t.Fatal("expected target outside account root to fail")
	}
	serviceError, ok := err.(*Error)
	if !ok || serviceError.Code != "target.path_outside_account" {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestBrowseRejectsPathOutsideTargetRoot(t *testing.T) {
	targetService, _ := newTargetTestService(t)
	target, err := targetService.Create(context.Background(), 1, SaveTargetCommand{ConnectionID: 1, Name: "Movies", RootPath: "/media/Movies", LibraryType: "movie", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = targetService.Browse(context.Background(), target.ID, "/media/TV", false)
	if err == nil {
		t.Fatal("expected path outside target root to fail")
	}
	serviceError, ok := err.(*Error)
	if !ok || serviceError.Code != "target.path_outside_root" {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestBrowseConnectionStartsAtAccountRootAndRejectsEscape(t *testing.T) {
	targetService, db := newTargetTestService(t)
	if err := db.Model(&model.OpenListConnection{}).Where("id = ?", 1).Update("base_path", "/media/").Error; err != nil {
		t.Fatal(err)
	}
	level, err := targetService.BrowseConnection(context.Background(), 1, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if level.RootPath != "/media" || level.Path != "/media" || len(level.Entries) != 1 || level.Entries[0].Name != "Movies" {
		t.Fatalf("unexpected connection directory level: %#v", level)
	}

	_, err = targetService.BrowseConnection(context.Background(), 1, "/outside", false)
	if err == nil {
		t.Fatal("expected path outside account root to fail")
	}
	serviceError, ok := err.(*Error)
	if !ok || serviceError.Code != "target.path_outside_account" {
		t.Fatalf("unexpected error: %#v", err)
	}
}

func TestDeleteTargetRemovesScanCatalogAtomically(t *testing.T) {
	targetService, db := newTargetTestService(t)
	target, err := targetService.Create(context.Background(), 1, SaveTargetCommand{ConnectionID: 1, Name: "Movies", RootPath: "/media/Movies", LibraryType: "movie", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now()
	scan := model.ScanRun{TargetID: target.ID, Status: "succeeded", StartedAt: &startedAt, CandidateCount: 1}
	if err := db.Create(&scan).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MediaCandidate{ScanID: scan.ID, TargetID: target.ID, Path: "/media/Movies/Film", Kind: "movie", Fingerprint: "sha256:test", Status: "ready"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ScrapePreview{TargetID: target.ID, CandidateID: 1, ActorID: 1, TMDBID: 1, MediaType: "movie", Fingerprint: "sha256:test", MatchJSON: "{}", PlanJSON: "{}", ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := targetService.Delete(target.ID, 1); err != nil {
		t.Fatal(err)
	}
	var scanCount, candidateCount, previewCount int64
	db.Model(&model.ScanRun{}).Where("target_id = ?", target.ID).Count(&scanCount)
	db.Model(&model.MediaCandidate{}).Where("target_id = ?", target.ID).Count(&candidateCount)
	db.Model(&model.ScrapePreview{}).Where("target_id = ?", target.ID).Count(&previewCount)
	if scanCount != 0 || candidateCount != 0 || previewCount != 0 {
		t.Fatalf("catalog was not deleted: scans=%d candidates=%d previews=%d", scanCount, candidateCount, previewCount)
	}
}

func TestLocalRootsByMediaType(t *testing.T) {
	s, _ := newTargetTestService(t)
	first, video, audio, shared := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	missing := filepath.Join(first, "missing")
	link := filepath.Join(first, "link")
	if err := os.Symlink(audio, link); err != nil {
		t.Fatal(err)
	}
	s.local = configuredStorage("", []string{first, video, shared, missing, link})
	s.SetMusicRoots([]string{audio, shared})
	status := s.LocalStatus()
	if status.Root != first || len(status.VideoRoots) != 5 || status.VideoRoots[3].Mounted || status.VideoRoots[4].Readable || !status.MusicRoots[0].Readable {
		t.Fatalf("%+v", status)
	}
	ctx := t.Context()
	if level, err := s.BrowseLocal(ctx, ""); err != nil || level.Path != first || len(level.Entries) != 0 {
		t.Fatal(level, err)
	}
	for _, kind := range []string{"movie", "tv", "anime", "music"} {
		root, other := video, audio
		if kind == "music" {
			root, other = audio, video
		}
		child := filepath.Join(root, kind)
		if err := os.Mkdir(child, 0700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{root, child, shared} {
			selected := root
			if path == shared {
				selected = shared
			}
			level, err := s.BrowseRoot(ctx, kind, selected, path)
			if err != nil || level.Path != path {
				t.Fatal(level, err)
			}
		}
		if _, err := s.BrowseRoot(ctx, kind, other, other); err == nil {
			t.Fatal("wrong type", kind)
		}
		if _, err := s.BrowseRoot(ctx, kind, root, shared); err == nil {
			t.Fatal("crossed selected root")
		}
		cmd := SaveTargetCommand{SourceType: "local", Name: kind, LibraryType: kind, RootPath: other}
		if _, err := s.Create(ctx, 1, cmd); err == nil {
			t.Fatal("saved unauthorized target")
		}
		cmd.RootPath = root
		target, err := s.Create(ctx, 1, cmd)
		if err != nil {
			t.Fatal(err)
		}
		cmd.RootPath = child
		if _, err = s.Update(ctx, target.ID, 1, cmd); err != nil {
			t.Fatal(err)
		}
		if level, err := s.Browse(ctx, target.ID, "", false); err != nil || level.Path != child {
			t.Fatal(level, err)
		}
		if _, err = s.Browse(ctx, target.ID, root, false); err == nil {
			t.Fatal("escaped target")
		}
	}
	for _, pair := range [][2]string{{first, link}, {link, link}, {first, first + "/../"}, {missing, missing}, {"/", "/"}, {first, first + "suffix"}} {
		if _, err := s.BrowseRoot(ctx, "movie", pair[0], pair[1]); err == nil {
			t.Fatal(pair)
		}
	}
}
