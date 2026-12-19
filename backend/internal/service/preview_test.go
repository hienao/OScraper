package service

import (
	"context"
	"fmt"
	"testing"

	"oscraper/internal/model"
	"oscraper/internal/openlist"
	"oscraper/internal/provider/tmdb"
	"oscraper/pkg/cryptoutil"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type stubTMDBCatalog struct {
	results     []tmdb.SearchResult
	detail      *tmdb.Detail
	searches    int
	kind        string
	requestedID int
	detailErr   error
}

type stubCandidateInspector struct {
	inspection *CandidateInspection
	err        error
}

func (s stubCandidateInspector) InspectCandidate(context.Context, uint, uint, bool) (*CandidateInspection, error) {
	return s.inspection, s.err
}

func (s *stubTMDBCatalog) Search(context.Context, tmdb.Config, string, string, int) ([]tmdb.SearchResult, error) {
	s.searches++
	return append([]tmdb.SearchResult(nil), s.results...), nil
}

func (s *stubTMDBCatalog) Detail(_ context.Context, _ tmdb.Config, kind string, id int) (*tmdb.Detail, error) {
	s.kind, s.requestedID = kind, id
	if s.detailErr != nil {
		return nil, s.detailErr
	}
	copy := *s.detail
	return &copy, nil
}

func newPreviewTestService(t *testing.T, provider *stubTMDBCatalog) (*PreviewService, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:preview-%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.ScrapeTarget{}, &model.ScanRun{}, &model.MediaCandidate{}, &model.ScrapePreview{}, &model.SystemSetting{}, &model.AdminAuditLog{}); err != nil {
		t.Fatal(err)
	}
	cipher, err := cryptoutil.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cipher.Encrypt("tmdb-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SystemSetting{Key: settingTMDBAPIKey, Value: encrypted, IsSecret: true}).Error; err != nil {
		t.Fatal(err)
	}
	target := model.ScrapeTarget{Name: "Movies", RootPath: "/movies", LibraryType: "movie", RenameEnabled: true, Enabled: true}
	if err := db.Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	scan := model.ScanRun{TargetID: target.ID, Status: "succeeded"}
	if err := db.Create(&scan).Error; err != nil {
		t.Fatal(err)
	}
	candidate := model.MediaCandidate{
		ScanID: scan.ID, TargetID: target.ID, Path: "/movies/Arrival.mkv", Kind: "movie",
		Fingerprint: "sha256:original", RepresentativeFile: "Arrival.mkv", ParsedTitle: "Arrival", VideoCount: 1, Status: "ready",
	}
	year := 2016
	candidate.Year = &year
	if err := db.Create(&candidate).Error; err != nil {
		t.Fatal(err)
	}
	settings := NewSettingService(db, cipher, stubTMDBTester{})
	return NewPreviewService(db, settings, provider), db
}

func TestPreviewSearchPrioritizesExactYear(t *testing.T) {
	provider := &stubTMDBCatalog{results: []tmdb.SearchResult{
		{ID: 1, Title: "Arrival", Year: 2024, VoteAverage: 9.0},
		{ID: 2, Title: "Arrival", Year: 2016, VoteAverage: 7.6},
	}}
	service, _ := newPreviewTestService(t, provider)
	results, err := service.Search(context.Background(), 1, SearchPreviewCommand{CandidateID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].ID != 2 {
		t.Fatalf("exact year was not preferred: %#v", results)
	}
}

func TestCreatePreviewPersistsImmutableMatchAndPlan(t *testing.T) {
	provider := &stubTMDBCatalog{detail: &tmdb.Detail{ID: 329865, MediaType: "movie", Title: "Arrival/降临", OriginalTitle: "Arrival", Year: 2016, Overview: "First snapshot", PosterURL: "https://image.example/poster.jpg", BackdropURL: "https://image.example/backdrop.jpg"}}
	service, _ := newPreviewTestService(t, provider)
	created, err := service.Create(context.Background(), 1, 1, CreatePreviewCommand{CandidateID: 1, TMDBID: 329865})
	if err != nil {
		t.Fatal(err)
	}
	if !created.Plan.ReadOnly || !created.Plan.Ready || !created.Plan.OrganizeFlatMovie || created.Fingerprint != "sha256:original" {
		t.Fatalf("unexpected preview: %#v", created)
	}
	if created.Plan.ProposedDirectoryName != "Arrival／降临 (2016) {tmdbid-329865}" || len(created.Plan.GeneratedFiles) != 3 {
		t.Fatalf("unexpected plan: %#v", created.Plan)
	}
	provider.detail.Overview = "Changed provider data"
	loaded, err := service.Get(1, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Match.Overview != "First snapshot" || loaded.Plan.ProposedDirectoryName != created.Plan.ProposedDirectoryName {
		t.Fatalf("preview snapshot was not immutable: %#v", loaded)
	}
}

func TestRenameDisabledKeepsMetadataAtCurrentLocation(t *testing.T) {
	provider := &stubTMDBCatalog{detail: &tmdb.Detail{ID: 329865, MediaType: "movie", Title: "Arrival", Year: 2016}}
	service, db := newPreviewTestService(t, provider)
	if err := db.Model(&model.ScrapeTarget{}).Where("id = ?", 1).Update("rename_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	created, err := service.Create(context.Background(), 1, 1, CreatePreviewCommand{CandidateID: 1, TMDBID: 329865})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Plan.ProposedDirectoryRenames) != 0 || len(created.Plan.ProposedFileRenames) != 0 || created.Plan.ProposedDirectoryPath != "/movies" {
		t.Fatalf("rename-disabled plan contains mutations: %#v", created.Plan)
	}
	if created.Plan.GeneratedFiles[0] != "/movies/Arrival (2016) {tmdbid-329865}.nfo" {
		t.Fatalf("metadata target escaped current directory: %#v", created.Plan.GeneratedFiles)
	}
}

func TestCreatePreviewRejectsCandidateChangedAfterScan(t *testing.T) {
	provider := &stubTMDBCatalog{detail: &tmdb.Detail{ID: 329865, MediaType: "movie", Title: "Arrival", Year: 2016}}
	service, _ := newPreviewTestService(t, provider)
	service.inspector = stubCandidateInspector{inspection: &CandidateInspection{
		Entries:     []openlist.DirectoryEntry{{Name: "Arrival.mkv", Path: "/movies/Arrival.mkv", Size: 200}},
		Fingerprint: "sha256:changed",
		Stale:       true,
	}}
	_, err := service.Create(context.Background(), 1, 1, CreatePreviewCommand{CandidateID: 1, TMDBID: 329865})
	serviceError, ok := err.(*Error)
	if !ok || serviceError.Code != "preview.stale" {
		t.Fatalf("changed candidate did not reject preview creation: %#v", err)
	}
}

func TestPreviewMatchingModes(t *testing.T) {
	const title = "哪吒之魔童闹海"
	provider := &stubTMDBCatalog{results: []tmdb.SearchResult{
		{ID: 1432009, Title: "不破不立：哪吒之魔童闹海幕后纪录片", Year: 2025, VoteAverage: 9},
		{ID: 980477, Title: title, Year: 2025},
	}, detail: &tmdb.Detail{ID: 980477, Title: title, Year: 2025, MediaType: "movie"}}
	svc, db := newPreviewTestService(t, provider)
	ctx := context.Background()
	cmd := SearchPreviewCommand{CandidateID: 1, Title: title, Year: 2025}
	updatePath := func(name string) {
		t.Helper()
		if err := db.Model(&model.MediaCandidate{}).Where("id = ?", 1).Update("path", name).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(count, first int) {
		t.Helper()
		results, err := svc.Search(ctx, 1, cmd)
		if err != nil || len(results) != count || results[0].ID != first {
			t.Fatalf("got %+v, %v", results, err)
		}
	}
	updatePath("/media/movie/哪吒之魔童闹海 (2025) {tmdbid=980477}")
	check(1, 980477)
	if provider.searches != 0 || provider.kind != "movie" || provider.requestedID != 980477 {
		t.Fatal("expected direct movie lookup")
	}
	provider.detailErr = &tmdb.Error{Code: "tmdb.not_found", Message: "not found"}
	if _, err := svc.Search(ctx, 1, cmd); err == nil || provider.searches != 0 {
		t.Fatal("missing ID silently fell back to search")
	}
	cmd.Unfiltered = true
	check(2, 1432009)
	cmd.Unfiltered = false
	updatePath("/media/movie/哪吒之魔童闹海 (2025) {tmdbid=0}")
	if _, err := svc.Search(ctx, 1, cmd); err == nil {
		t.Fatal("invalid marker ignored")
	}
	updatePath("/media/movie/哪吒之魔童闹海 (2025)")
	check(1, 980477)
	provider.results = append(provider.results, tmdb.SearchResult{ID: 3, OriginalTitle: title, Year: 2025, VoteAverage: 8})
	check(2, 3)
	if _, err := svc.Create(ctx, 1, 1, CreatePreviewCommand{CandidateID: 1, Title: title, Year: 2025}); err == nil {
		t.Fatal("ambiguous matches require a choice")
	} else if code, _ := errorCodeOf(err); code != "tmdb.ambiguous" {
		t.Fatal(err)
	}
	cmd.Year = 2024
	check(3, 1432009)
	if err := db.Model(&model.MediaCandidate{}).Where("id = ?", 1).Update("year", nil).Error; err != nil {
		t.Fatal(err)
	}
	cmd.Year = 0
	check(3, 1432009)
}
