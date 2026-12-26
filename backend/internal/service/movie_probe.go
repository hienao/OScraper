package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"oscraper/internal/model"
	"oscraper/internal/openlist"
)

type MovieAudio struct {
	Codec    string `json:"codec"`
	Language string `json:"language"`
}

type MovieStreams struct {
	Width        int          `json:"width"`
	Height       int          `json:"height"`
	DynamicRange string       `json:"dynamic_range"`
	VideoCodec   string       `json:"video_codec"`
	Audio        []MovieAudio `json:"audio"`
	Duration     int          `json:"duration_seconds"`
}

type movieProbe struct {
	storage *localStorage
	run     func(context.Context, *os.File) *MovieStreams
	slots   chan struct{}
	mu      sync.Mutex
	cache   map[string]probeRecord
}
type probeRecord struct {
	info    os.FileInfo
	streams *MovieStreams
}

func newMovieProbe(storage *localStorage) *movieProbe {
	return &movieProbe{storage: storage, run: runFFprobe, slots: make(chan struct{}, 2), cache: make(map[string]probeRecord)}
}

func (p *movieProbe) inspect(ctx context.Context, target *model.ScrapeTarget, candidate *model.MediaCandidate, entries []openlist.DirectoryEntry) map[string]*MovieStreams {
	if p == nil || sourceType(target) != "local" || candidate.Kind != "movie" {
		return nil
	}
	videos := movieMainVideoEntries(candidate, entries)
	if len(videos) < 2 || len(videos) > 8 {
		return nil
	}
	results := make([]*MovieStreams, len(videos))
	var wg sync.WaitGroup
	for i, v := range videos {
		if !openlist.IsWithinPath(target.RootPath, v.Path) {
			continue
		}
		wg.Go(func() { results[i] = p.read(ctx, v.Path) })
	}
	wg.Wait()
	out := make(map[string]*MovieStreams, len(videos))
	for i, v := range videos {
		out[v.Path] = results[i]
	}
	return out
}

func sameMovieFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (p *movieProbe) read(ctx context.Context, name string) *MovieStreams {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return nil
	}
	storage, err := p.storage.forPath(name)
	if err != nil {
		return nil
	}
	path, err := storage.secureExisting(name, false)
	if err != nil {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	p.mu.Lock()
	cached, ok := p.cache[path]
	p.mu.Unlock()
	if ok && sameMovieFile(cached.info, info) {
		return cached.streams
	}

	// Confine even a concurrent directory swap and never follow a replacement symlink.
	root, err := os.OpenRoot(storage.root)
	if err != nil {
		return nil
	}
	defer root.Close()
	rel, err := filepath.Rel(storage.root, path)
	if err != nil {
		return nil
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !sameMovieFile(info, before) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	streams := p.run(ctx, f)
	after, err := f.Stat()
	if ctx.Err() != nil || streams == nil || err != nil || !sameMovieFile(before, after) {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.cache) >= 1024 {
		for key := range p.cache {
			delete(p.cache, key)
			break
		}
	}
	p.cache[path] = probeRecord{after, streams}
	return streams
}

// Limit stdout even for hostile containers with thousands of streams.
type probeOutput struct{ buf bytes.Buffer }

func (b *probeOutput) Write(data []byte) (int, error) {
	if b.buf.Len()+len(data) > 256<<10 {
		return 0, io.ErrShortBuffer
	}
	return b.buf.Write(data)
}

func runFFprobe(ctx context.Context, file *os.File) *MovieStreams {
	// fd: uses seekable stdin. Neither file: nor network protocols are permitted.
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "fd",
		"-format_whitelist", "mov,matroska,mpegts,mpeg,avi,flv,asf,rm",
		"-threads", "1", "-show_entries", "stream=codec_type,codec_name,width,height,color_transfer,duration:stream_disposition=attached_pic,timed_thumbnails:stream_tags=language:stream_side_data=side_data_type:format=duration",
		"-of", "json", "-i", "fd:")
	var out probeOutput
	cmd.Stdin = file
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return nil
	}
	return parseMovieStreams(out.buf.Bytes())
}

type ffStream struct {
	Type          string `json:"codec_type"`
	Codec         string `json:"codec_name"`
	Width, Height int
	Transfer      string `json:"color_transfer"`
	Duration      string
	Disposition   struct {
		Cover     int `json:"attached_pic"`
		Thumbnail int `json:"timed_thumbnails"`
	}
	Tags     struct{ Language string }
	SideData []struct {
		Type string `json:"side_data_type"`
	} `json:"side_data_list"`
}

func (s ffStream) dynamicRange() string {
	hdr10, plus := false, false
	for _, side := range s.SideData {
		kind := strings.ToLower(side.Type)
		switch {
		case strings.Contains(kind, "dovi"), strings.Contains(kind, "dolby vision"):
			return "Dolby Vision"
		case strings.Contains(kind, "hdr10+"), strings.Contains(kind, "2094-40"):
			plus = true
		case strings.Contains(kind, "mastering display"), strings.Contains(kind, "content light"):
			hdr10 = true
		}
	}
	switch s.Transfer {
	case "smpte2084":
		if plus {
			return "HDR10+"
		}
		if hdr10 {
			return "HDR10"
		}
		return "HDR"
	case "arib-std-b67":
		return "HLG"
	case "bt709", "smpte170m", "bt470bg", "iec61966-2-1":
		return "SDR"
	}
	return ""
}

var streamToken = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,24}$`)

func codecName(name string) string {
	if !streamToken.MatchString(name) {
		return ""
	}
	return strings.ToUpper(name)
}

func parseMovieStreams(data []byte) *MovieStreams {
	var result struct {
		Streams []ffStream
		Format  struct{ Duration string }
	}
	if json.Unmarshal(data, &result) != nil {
		return nil
	}
	m := &MovieStreams{Audio: []MovieAudio{}}
	duration := result.Format.Duration
	for _, s := range result.Streams {
		switch s.Type {
		case "video":
			if m.Width != 0 || s.Disposition.Cover != 0 || s.Disposition.Thumbnail != 0 || s.Width <= 0 || s.Height <= 0 {
				continue
			}
			m.Width, m.Height, m.VideoCodec, m.DynamicRange = s.Width, s.Height, codecName(s.Codec), s.dynamicRange()
			if duration == "" || duration == "N/A" {
				duration = s.Duration
			}
		case "audio":
			lang := strings.ToLower(s.Tags.Language)
			if lang == "und" || !streamToken.MatchString(lang) {
				lang = ""
			}
			m.Audio = append(m.Audio, MovieAudio{codecName(s.Codec), lang})
		}
	}
	if m.Width == 0 {
		return nil
	}
	if d, err := strconv.ParseFloat(duration, 64); err == nil && d > 0 && d < 1e9 {
		m.Duration = int(math.Round(d))
	}
	return m
}

func (m MovieStreams) resolution() string {
	// Common scope crops retain the release width but lose the black bars.
	height := m.Height
	for _, size := range [][2]int{{7680, 4320}, {3840, 2160}, {1920, 1080}, {1280, 720}} {
		if m.Width == size[0] && height < size[1] && height >= size[1]*2/3 {
			height = size[1]
			break
		}
	}
	return fmt.Sprintf("%dp", height)
}
