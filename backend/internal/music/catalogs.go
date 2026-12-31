package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	neteaseEndpoint = "https://music.163.com/api/search/get/web"
	detailEndpoint  = "https://music.163.com/api/song/detail"
	qqEndpoint      = "https://c.y.qq.com/soso/fcgi-bin/client_search_cp"
	itunesEndpoint  = "https://itunes.apple.com/search"
)

func (p HTTPProvider) Builtin() bool {
	switch p.Endpoint {
	case neteaseEndpoint, detailEndpoint, qqEndpoint, itunesEndpoint, recordingEndpoint:
		return true
	}
	return false
}

func builtinHost(host string) bool {
	switch strings.TrimSuffix(strings.ToLower(host), ".") {
	case "music.163.com", "c.y.qq.com", "itunes.apple.com", "musicbrainz.org":
		return true
	}
	return false
}

func validYear(y int) int {
	if y >= 1000 && y <= time.Now().Year()+1 {
		return y
	}
	return 0
}
func dateYear(date string) int {
	y, _ := strconv.Atoi(date[:min(4, len(date))])
	return validYear(y)
}
func publishYear(seconds int64) int {
	if seconds <= 0 {
		return 0
	}
	return validYear(time.Unix(seconds, 0).UTC().Add(8 * time.Hour).Year())
}

var covers = map[string]*regexp.Regexp{
	"netease":     regexp.MustCompile(`^https://p[0-9]+\.music\.126\.net/[a-zA-Z0-9_=-]+/[0-9]+\.(jpg|png|jpeg)$`),
	"qqmusic":     regexp.MustCompile(`^https://y\.gtimg\.cn/music/photo_new/T002R300x300M000[a-zA-Z0-9]+\.jpg$`),
	"itunes":      regexp.MustCompile(`^https://is[0-9]+(-ssl)?\.mzstatic\.com/image/thumb/[a-zA-Z0-9_./~-]+\.(jpg|png|jpeg)$`),
	"musicbrainz": regexp.MustCompile(`^https://coverartarchive\.org/release/[0-9a-fA-F-]{36}/front$`),
}

func safeCover(name, raw string) string {
	if strings.HasPrefix(raw, "http://") {
		raw = "https://" + strings.TrimPrefix(raw, "http://")
	}
	if re := covers[name]; re != nil && len(raw) <= 1024 && !strings.Contains(raw, "..") && re.MatchString(raw) {
		return raw
	}
	return ""
}

type performer struct{ Name string }

func credits(names []performer) string {
	var parts []string
	for _, v := range names {
		if name := clean(v.Name); name != "" {
			parts = append(parts, name)
		}
	}
	return strings.Join(parts, " / ")
}

type netSong struct {
	Duration, Dt int64
	Alias        []string
	ID           int64
	Name         string
	Artists      []performer
	Album        struct {
		Name, PicURL string
		PublishTime  int64
	}
}

func businessError(name string, code int) error {
	if code == 429 || code == 503 {
		return fmt.Errorf("HTTP %d (%s business code)", code, name)
	}
	return fmt.Errorf("%s rejected search (code %d)", name, code)
}
func decodeNetEase(data []byte, detail bool) ([]Candidate, error) {
	var v struct {
		Code   int
		Result struct {
			Songs     []netSong
			SongCount *int
		}
		Songs []netSong
	}
	invalid := errors.New("invalid NetEase response")
	if json.Unmarshal(data, &v) != nil {
		return nil, invalid
	}
	if v.Code != 200 {
		return nil, businessError("NetEase", v.Code)
	}
	songs := v.Result.Songs
	if detail {
		songs = v.Songs
	} else if len(songs) == 0 && v.Result.SongCount != nil && *v.Result.SongCount == 0 {
		return nil, nil
	}
	if songs == nil {
		return nil, invalid
	}
	var out []Candidate
	seen := map[int64]bool{}
	for _, s := range songs {
		if s.ID <= 0 || seen[s.ID] || (!detail && clean(s.Name) == "") {
			continue
		}
		seen[s.ID] = true
		out = append(out, Candidate{Duration: float64(max(s.Duration, s.Dt)) / 1000, Version: strings.Join(s.Alias, " / "), ID: strconv.FormatInt(s.ID, 10), Title: clean(s.Name), Artist: credits(s.Artists), Album: clean(s.Album.Name), Year: publishYear(s.Album.PublishTime / 1000), ArtworkURL: safeCover("netease", s.Album.PicURL)})
		if len(out) == 5 {
			break
		}
	}
	if len(songs) > 0 && len(out) == 0 {
		return nil, invalid
	}
	return out, nil
}

// One optional lookup per distinct set of missing IDs. Reuse shared cancellation,
// cache and backoff independently so a detail outage never discards search hits.
func (p HTTPProvider) enrichNetEase(ctx context.Context, cs []Candidate) {
	var ids []string
	for _, c := range cs {
		if c.ArtworkURL == "" || c.Year == 0 || c.Artist == "" || c.Album == "" {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	p.Endpoint = detailEndpoint
	details, err := p.Search(ctx, Tags{Title: "[" + strings.Join(ids, ",") + "]"})
	if err != nil {
		return
	}
	for i := range cs {
		c := &cs[i]
		for _, d := range details {
			if c.ID != d.ID {
				continue
			}
			if c.Duration == 0 {
				c.Duration = d.Duration
			}
			if c.Version == "" {
				c.Version = d.Version
			}
			if c.Year == 0 {
				c.Year = d.Year
			}
			if c.Artist == "" {
				c.Artist = d.Artist
			}
			if c.Album == "" {
				c.Album = d.Album
			}
			if c.ArtworkURL == "" {
				c.ArtworkURL = d.ArtworkURL
			}
		}
	}
}

func decodeQQ(data []byte) ([]Candidate, error) {
	var v struct {
		Code                  *int
		Subcode               int
		Message, Tips, Notice string
		Data                  struct {
			Song struct {
				List []struct {
					Interval                      int64
					SongID                        int64
					SongName, AlbumName, AlbumMid string
					Singer                        []performer
					PubTime                       int64
				}
			}
		}
	}
	invalid := errors.New("invalid QQ Music response")
	if json.Unmarshal(data, &v) != nil || v.Code == nil {
		return nil, invalid
	}
	if *v.Code != 0 {
		return nil, businessError("QQ Music", *v.Code)
	}
	if v.Subcode != 0 {
		return nil, businessError("QQ Music", v.Subcode)
	}
	for _, msg := range []string{v.Message, v.Tips, v.Notice} {
		if strings.Contains(msg, "跨域") || strings.Contains(strings.ToLower(msg), "cross-origin") {
			return nil, errors.New("QQ Music rejected cross-origin access")
		}
	}
	songs := v.Data.Song.List
	if songs == nil {
		return nil, invalid
	}
	var out []Candidate
	for _, s := range songs {
		if s.SongID <= 0 || clean(s.SongName) == "" {
			continue
		}
		cover := ""
		if s.AlbumMid != "" {
			cover = safeCover("qqmusic", "https://y.gtimg.cn/music/photo_new/T002R300x300M000"+s.AlbumMid+".jpg")
		}
		out = append(out, Candidate{Duration: float64(s.Interval), ID: strconv.FormatInt(s.SongID, 10), Title: clean(s.SongName), Artist: credits(s.Singer), Album: clean(s.AlbumName), Year: publishYear(s.PubTime), ArtworkURL: cover})
		if len(out) == 5 {
			break
		}
	}
	if len(out) == 0 && len(songs) > 0 {
		return nil, invalid
	}
	return out, nil
}
