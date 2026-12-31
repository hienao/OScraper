package music

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

// Read only a verified descriptor. A missing probe, unsupported container or
// estimated duration leaves the track available for manual review.
var probeSlots = make(chan struct{}, 3)

type limitedOutput struct{ buf bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 64<<10 {
		return 0, io.ErrShortBuffer
	}
	return b.buf.Write(p)
}
func AudioInfo(ctx context.Context, root, path string, info os.FileInfo, tags Tags) Tags {
	select {
	case probeSlots <- struct{}{}:
		defer func() { <-probeSlots }()
	case <-ctx.Done():
		return tags
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return tags
	}
	defer dir.Close()
	name, err := filepath.Rel(root, path)
	if err != nil {
		return tags
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return tags
	}
	defer f.Close()
	valid := func() bool {
		st, err := f.Stat()
		return err == nil && st.Mode().IsRegular() && os.SameFile(info, st) && st.Size() == info.Size() && st.ModTime().Equal(info.ModTime())
	}
	if !valid() {
		return tags
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "warning", "-protocol_whitelist", "fd",
		"-format_whitelist", "mp3,flac,mov,ogg,wav", "-threads", "1", "-select_streams", "a",
		"-show_entries", "stream=duration,sample_rate,bit_rate,bits_per_sample,bits_per_raw_sample,channels:format=bit_rate:format_tags=title,artist",
		"-of", "json", "-i", "fd:")
	var out, warnings limitedOutput
	cmd.Stdin = f
	cmd.Stdout = &out
	cmd.Stderr = &warnings
	var v struct {
		Streams []struct {
			Duration string
			Rate     string `json:"sample_rate"`
			Bitrate  string `json:"bit_rate"`
			Raw      string `json:"bits_per_raw_sample"`
			Bits     int    `json:"bits_per_sample"`
			Channels int
		}
		Format struct {
			Bitrate string `json:"bit_rate"`
			Tags    struct{ Title, Artist string }
		}
	}
	if cmd.Run() != nil || !valid() || json.Unmarshal(out.buf.Bytes(), &v) != nil || len(v.Streams) != 1 {
		return tags
	}
	a := v.Streams[0]
	tags.Channels = a.Channels
	tags.SampleRate, _ = strconv.Atoi(a.Rate)
	tags.BitDepth, _ = strconv.Atoi(a.Raw)
	if tags.BitDepth == 0 {
		tags.BitDepth = a.Bits
	}
	tags.Bitrate, _ = strconv.Atoi(a.Bitrate)
	if tags.Bitrate == 0 {
		tags.Bitrate, _ = strconv.Atoi(v.Format.Bitrate)
	}
	if d, err := strconv.ParseFloat(a.Duration, 64); err == nil && d > 0 && d < 86400 {
		tags.Duration = d
		tags.Reliable = warnings.buf.Len() == 0 && normalized(v.Format.Tags.Title) == normalized(tags.Title) && normalized(v.Format.Tags.Artist) == normalized(tags.Artist)
	}
	return tags
}

func normalized(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(norm.NFC.String(s)), " "))
}

var alternate = regexp.MustCompile(`(?i)现场|現場|翻唱|伴奏|纯音|純音|重制|重製|混音|演唱会|演唱會|版|串烧|合唱|清唱|原唱|加速|降速|变调|變調|カバー|ライブ|live|cover|remix|remaster|acoustic|instrumental|karaoke|demo|edit|version|unplugged|deluxe|tribute|sped up|slowed|re-record|feat\b|\b(ft|dj|mix|ver|ost|mono|extended)\b`)

func Recommendation(t Tags, file string, cs []Candidate, complete bool) string {
	if !complete || len(cs) != 1 {
		return "ambiguous"
	}
	c := cs[0]
	for _, s := range []string{file, t.Title, t.Artist, t.Album, t.AlbumArtist, c.Title, c.Artist, c.Album, c.AlbumArtist, c.Version} {
		if alternate.MatchString(normalized(s)) {
			return "version"
		}
	}
	if c.Version != "" {
		return "version"
	}
	for _, s := range []string{t.Title, t.Artist} {
		switch normalized(s) {
		case "", "unknown", "unknown artist", "untitled", "未知", "未知歌手", "未知艺术家", "various artists":
			return "metadata"
		}
	}
	conflict := func(a, b string) bool { return a != "" && b != "" && normalized(a) != normalized(b) }
	if c.ID == "" || t.Cue || normalized(t.Title) != normalized(c.Title) || normalized(t.Artist) != normalized(c.Artist) ||
		conflict(t.Album, c.Album) || conflict(t.AlbumArtist, c.AlbumArtist) {
		return "metadata"
	}
	if !t.Reliable || !(t.Duration >= 30 && t.Duration <= 1800 && c.Duration >= 30 && c.Duration <= 1800) {
		return "duration"
	}
	if math.Abs(t.Duration-c.Duration) > math.Min(2, t.Duration*.01)+1e-9 {
		return "distance"
	}
	return "eligible"
}
