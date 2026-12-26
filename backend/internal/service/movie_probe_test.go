package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"oscraper/internal/model"
	"oscraper/internal/openlist"
	"oscraper/internal/provider/tmdb"
)

func TestLocalMovieLabels(t *testing.T) {
	const title = "惊天魔盗团 (2013)"
	dir := "/media/" + title
	target := &model.ScrapeTarget{SourceType: "local", RootPath: "/media", RenameEnabled: true}
	candidate := &model.MediaCandidate{Path: dir, Kind: "movie", VideoCount: 2}
	detail := &tmdb.Detail{ID: 75656, Title: "惊天魔盗团", Year: 2013}
	entries := []openlist.DirectoryEntry{}
	for _, name := range []string{"a.mkv", "b.mkv", "a.zh.srt"} {
		entries = append(entries, openlist.DirectoryEntry{Name: name, Path: dir + "/" + name})
	}
	a, b := entries[0].Path, entries[1].Path
	base := MovieStreams{Width: 1920, Height: 800, DynamicRange: "SDR", VideoCodec: "H264", Audio: []MovieAudio{{"AAC", "eng"}}, Duration: 7200}
	for _, tc := range []struct {
		name         string
		change       func(*MovieStreams)
		wantA, wantB string
	}{
		{"resolution", func(m *MovieStreams) { m.Width = 3840; m.Height = 1608; m.DynamicRange = "HDR10" }, "1080p", "2160p"},
		{"range", func(m *MovieStreams) { m.DynamicRange = "Dolby Vision"; m.VideoCodec = "HEVC" }, "1080p SDR", "1080p Dolby Vision"},
		{"video", func(m *MovieStreams) { m.VideoCodec = "HEVC" }, "1080p H264", "1080p HEVC"},
		{"audio", func(m *MovieStreams) { m.Audio = []MovieAudio{{"DTS", "zho"}} }, "1080p AAC", "1080p DTS"},
		{"language", func(m *MovieStreams) { m.Audio = []MovieAudio{{"AAC", "zho"}} }, "1080p eng", "1080p zho"},
		{"duration", func(m *MovieStreams) { m.Duration = 7231 }, "1080p 2h00m00s", "1080p 2h00m31s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := base
			tc.change(&other)
			streams := map[string]*MovieStreams{a: &base, b: &other}
			plan := buildPreviewWithVersions(target, candidate, detail, entries, nil, versionInputs{streams: streams})
			if !plan.Ready || plan.MovieVersions[0].Label != tc.wantA || plan.MovieVersions[1].Label != tc.wantB || plan.MovieVersions[1].LabelSource != "probe" {
				t.Fatalf("%+v", plan.MovieVersions)
			}
			found := false
			for _, r := range plan.ProposedFileRenames {
				if strings.HasSuffix(r.TargetPath, " - "+tc.wantA+".zh.srt") {
					found = true
				}
			}
			if !found {
				t.Fatal(plan.ProposedFileRenames)
			}
		})
	}
	inputs := versionInputs{streams: map[string]*MovieStreams{a: &base, b: &base}}
	plan := buildPreviewWithVersions(target, candidate, detail, entries, nil, inputs)
	if plan.Ready || plan.Conflicts[0].Code != "movie_version_label_duplicate" {
		t.Fatal(plan.Conflicts)
	}
	inputs.overrides = map[string]string{b: " "}
	if plan = buildPreviewWithVersions(target, candidate, detail, entries, nil, inputs); plan.Ready {
		t.Fatal("empty override accepted")
	}
	inputs.overrides[b] = "手动版"
	target.RenameEnabled = false
	plan = buildPreviewWithVersions(target, candidate, detail, entries, nil, inputs)
	if !plan.Ready || len(plan.ProposedFileRenames) != 0 || plan.MovieVersions[1].Label != "手动版" {
		t.Fatal(plan.MovieVersions)
	}
	entries[0].Name = "Film.Directors.Cut.2160p.mkv"
	entries[1].Name = "电影 - 加长版 720p.mkv"
	labels := probedLabels(entries, inputs.streams)
	if labels[a] != "Director's Cut 1080p" || labels[b] != "加长版 1080p" {
		t.Fatal(labels)
	}
}

func TestMovieStreamMetadata(t *testing.T) {
	for _, tc := range []struct{ transfer, side, want string }{
		{"smpte2084", "DOVI configuration record", "Dolby Vision"},
		{"smpte2084", "Mastering display metadata", "HDR10"},
		{"smpte2084", "", "HDR"}, {"arib-std-b67", "", "HLG"}, {"bt709", "", "SDR"}, {"", "", ""},
	} {
		data := fmt.Sprintf(`{"streams":[{"codec_type":"video","width":800,"height":800,"disposition":{"attached_pic":1}},{"codec_type":"video","width":3840,"height":2160,"codec_name":"hevc","color_transfer":%q,"side_data_list":[{"side_data_type":%q}]},{"codec_type":"audio","codec_name":"aac","tags":{"language":"eng"}},{"codec_type":"audio","codec_name":"dts","tags":{"language":"../../foo"}}],"format":{"duration":"6941.8"}}`, tc.transfer, tc.side)
		m := parseMovieStreams([]byte(data))
		if m == nil || m.Width != 3840 || m.DynamicRange != tc.want || m.Duration != 6942 || m.VideoCodec != "HEVC" || len(m.Audio) != 2 || m.Audio[1].Language != "" {
			t.Fatalf("%+v", m)
		}
	}
	if parseMovieStreams([]byte(`{"streams":[{"codec_type":"video","width":800,"height":800,"disposition":{"attached_pic":1}}]}`)) != nil {
		t.Fatal("cover selected")
	}
}

func TestMovieProbeScopeCacheAndFallback(t *testing.T) {
	root := t.TempDir()
	target := &model.ScrapeTarget{SourceType: "openlist", RootPath: root}
	candidate := &model.MediaCandidate{Path: root, Kind: "movie"}
	p := newMovieProbe(configuredStorage("", []string{t.TempDir(), root}))
	var calls atomic.Int32
	p.run = func(ctx context.Context, f *os.File) *MovieStreams {
		calls.Add(1)
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing timeout")
		}
		return &MovieStreams{Width: 1920, Height: 1080}
	}
	for _, name := range []string{"a.1080p.mkv", "b.720p.mkv", "film-trailer.mp4"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	entries, err := p.storage.ListDirectory(ctx, root, false)
	if err != nil {
		t.Fatal(err)
	}
	p.inspect(ctx, target, candidate, entries)
	target.SourceType = "local"
	p.inspect(ctx, target, candidate, entries[:1])
	candidate.Kind = "tv"
	p.inspect(ctx, target, candidate, entries)
	candidate.Kind = "movie"
	link := filepath.Join(root, "link.mkv")
	if err := os.Symlink(entries[0].Path, link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, filepath.Dir(root), root, "https://invalid/video.mkv"} {
		if p.read(ctx, bad) != nil {
			t.Fatal(bad)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected probe")
	}
	for range 2 {
		p.inspect(ctx, target, candidate, entries)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected two cached movies, got %d", calls.Load())
	}
	if err := os.WriteFile(entries[0].Path, []byte("updated fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	p.inspect(ctx, target, candidate, entries)
	if calls.Load() != 3 {
		t.Fatal("stale probe")
	}
	p = newMovieProbe(p.storage)
	p.run = func(context.Context, *os.File) *MovieStreams { return nil }
	failed := p.inspect(ctx, target, candidate, entries)
	plan := buildPreviewWithVersions(target, candidate, &tmdb.Detail{Title: "Film", Year: 2013, ID: 1}, entries, nil, versionInputs{streams: failed})
	if !plan.Ready || !plan.MovieVersions[0].ProbeFailed || plan.MovieVersions[1].Label != "720p" {
		t.Fatal(plan.MovieVersions)
	}
	p.run = func(ctx context.Context, f *os.File) *MovieStreams { <-ctx.Done(); return nil }
	deadline, cancel := context.WithTimeout(ctx, time.Millisecond*10)
	defer cancel()
	if p.read(deadline, entries[0].Path) != nil || deadline.Err() == nil {
		t.Fatal("failed probes should be retried and cancellable")
	}
}

func TestLocalMovieRealPreview(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " unavailable")
		}
	}
	protocols, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-protocols").Output()
	if err != nil || !strings.Contains(string(protocols), "  fd\n") {
		t.Skip("ffprobe lacks fd support")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "惊天魔盗团 (2013)")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]string{"a.mp4": "1280x720", "b.mkv": "1920x1080"} {
		cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size="+size+":rate=1", "-f", "lavfi", "-i", "anullsrc", "-t", "2", "-c:v", "mpeg4", "-c:a", "aac", "-metadata:s:a:0", "language=eng", filepath.Join(dir, name))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	provider := &stubTMDBCatalog{detail: &tmdb.Detail{ID: 75656, Title: "惊天魔盗团", Year: 2013}}
	fixture, db := newPreviewTestService(t, provider)
	catalog := NewCatalogServiceWithLocalRoot(db, nil, nil, nil, root)
	catalog.SetLocalRoots([]string{t.TempDir(), root})
	service := NewPreviewService(db, fixture.settings, provider, catalog)
	entries, err := catalog.local.ListDirectory(t.Context(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.ScrapeTarget{}).Where("id=1").Updates(map[string]any{"source_type": "local", "root_path": root}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.MediaCandidate{}).Where("id=1").Updates(map[string]any{"path": dir, "video_count": 2, "fingerprint": fingerprint(entries)}).Error; err != nil {
		t.Fatal(err)
	}
	req := CreatePreviewCommand{CandidateID: 1, TMDBID: 75656}
	result, err := service.Create(t.Context(), 1, 1, req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Plan.Ready || len(result.Plan.MovieVersions) != 2 {
		t.Fatal(result.Plan.Conflicts)
	}
	for i, v := range result.Plan.MovieVersions {
		if v.Label != []string{"720p", "1080p"}[i] || v.Streams == nil || v.Streams.Duration != 2 || len(v.Streams.Audio) != 1 || v.Streams.Audio[0] != (MovieAudio{"AAC", "eng"}) {
			t.Fatalf("%+v %+v", v, v.Streams)
		}
	}
	req.MovieVersionLabels = map[string]string{entries[0].Path: "手动版"}
	service.probe.run = func(context.Context, *os.File) *MovieStreams { t.Error("cache missed"); return nil }
	batch := &BatchScrapeService{previews: service}
	auto, err := batch.createPreviewWithRetry(t.Context(), &model.ScrapeBatchRun{TargetID: 1, ActorID: 1}, &model.ScrapeBatchItem{CandidateID: 1}, 75656)
	if err != nil || !auto.Plan.Ready || auto.Plan.MovieVersions[0].TargetPath != result.Plan.MovieVersions[0].TargetPath {
		t.Fatalf("batch preview differs: %v", err)
	}
	updated, err := service.Create(t.Context(), 1, 1, req)
	if err != nil || updated.Plan.MovieVersions[0].Label != "手动版" {
		t.Fatal(err)
	}
	after, err := catalog.local.ListDirectory(t.Context(), dir, false)
	if err != nil || fingerprint(after) != fingerprint(entries) {
		t.Fatal("preview changed media")
	}
}

func TestMovieProbeConcurrency(t *testing.T) {
	root := t.TempDir()
	for i := range 8 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d.mkv", i)), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := newMovieProbe(newLocalStorage(root))
	entries, err := p.storage.ListDirectory(t.Context(), root, false)
	if err != nil {
		t.Fatal(err)
	}
	var active, calls atomic.Int32
	p.run = func(ctx context.Context, f *os.File) *MovieStreams {
		if active.Add(1) > 2 {
			t.Error("too many simultaneous probes")
		}
		defer active.Add(-1)
		calls.Add(1)
		time.Sleep(5 * time.Millisecond)
		return nil
	}
	p.inspect(t.Context(), &model.ScrapeTarget{RootPath: root, SourceType: "local"}, &model.MediaCandidate{Path: root, Kind: "movie"}, entries)
	if calls.Load() != 8 {
		t.Fatalf("got %d probes", calls.Load())
	}
}
