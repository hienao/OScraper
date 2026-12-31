package music

import (
	"bufio"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	id3 "github.com/bogem/id3v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"
)

type Tags struct {
	Artist, AlbumArtist, Album, Title, Genre string
	TrackNumber, DiscNumber, Year            int
	Duration                                 float64
	Codec                                    string
	Reliable                                 bool
	BitDepth, Bitrate, SampleRate, Channels  int
	EmbeddedArtwork, Cue                     bool
}

var supported = map[string]string{".mp3": "MP3", ".flac": "FLAC", ".m4a": "M4A", ".mp4": "M4A", ".ogg": "OGG", ".opus": "Opus", ".wav": "WAV"}

func Supported(path string) bool { _, ok := supported[strings.ToLower(filepath.Ext(path))]; return ok }
func Scan(root string) ([]string, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("music root is not a directory")
	}
	var out []string
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() && Supported(p) {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}
func Parse(path string) (Tags, error) {
	if !Supported(path) {
		return Tags{}, errors.New("unsupported audio format")
	}
	t := Tags{Title: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), Codec: supported[strings.ToLower(filepath.Ext(path))]}
	parseName(&t, t.Title)
	f, err := os.Open(path)
	if err != nil {
		return t, err
	}
	defer f.Close()
	if strings.EqualFold(filepath.Ext(path), ".m4a") || strings.EqualFold(filepath.Ext(path), ".mp4") {
		parseMP4Tags(&t, path)
	}
	if t.Codec == "FLAC" {
		if meta, e := flac.ParseMetadata(f); e == nil {
			for _, block := range meta.Meta {
				if block.Type != flac.VorbisComment {
					continue
				}
				vc, e := flacvorbis.ParseFromMetaDataBlock(*block)
				if e != nil {
					continue
				}
				for _, comment := range vc.Comments {
					key, value, _ := strings.Cut(comment, "=")
					switch strings.ToUpper(key) {
					case "TITLE":
						t.Title = value
					case "ARTIST":
						t.Artist = value
					case "ALBUM":
						t.Album = value
					case "ALBUMARTIST":
						t.AlbumArtist = value
					case "GENRE":
						t.Genre = value
					case "DATE":
						t.Year, _ = strconv.Atoi(value[:min(4, len(value))])
					case "TRACKNUMBER":
						t.TrackNumber, _ = strconv.Atoi(strings.Split(value, "/")[0])
					case "DISCNUMBER":
						t.DiscNumber, _ = strconv.Atoi(strings.Split(value, "/")[0])
					}
				}
			}
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".mp3") {
		if tag, e := id3.Open(path, id3.Options{Parse: true}); e == nil {
			defer tag.Close()
			if tag.Title() != "" {
				t.Title = tag.Title()
			}
			if tag.Artist() != "" {
				t.Artist = tag.Artist()
			}
			if tag.Album() != "" {
				t.Album = tag.Album()
			}
			t.Genre = tag.Genre()
			t.Year, _ = strconv.Atoi(tag.Year())
			if f := tag.GetTextFrame("TPE2"); f.Text != "" {
				t.AlbumArtist = f.Text
			}
			if f := tag.GetTextFrame("TPOS"); f.Text != "" {
				t.DiscNumber, _ = strconv.Atoi(strings.Split(f.Text, "/")[0])
			}
			if f := tag.GetTextFrame("TRCK"); f.Text != "" {
				t.TrackNumber, _ = strconv.Atoi(strings.Split(f.Text, "/")[0])
			}
		} else {
			parseID3(&t, f)
		}
	}
	if _, err := os.Stat(strings.TrimSuffix(path, filepath.Ext(path)) + ".cue"); err == nil {
		t.Cue = true
	}
	return t, nil
}
func parseName(t *Tags, n string) {
	parts := strings.Split(n, " - ")
	if len(parts) >= 2 {
		t.Artist = strings.TrimSpace(parts[0])
		t.Title = strings.TrimSpace(parts[len(parts)-1])
		if len(parts) > 2 {
			t.Album = strings.TrimSpace(parts[1])
		}
	}
	re := regexp.MustCompile(`(?i)\[(\d{4})\]`)
	if m := re.FindStringSubmatch(n); len(m) > 0 {
		t.Year, _ = strconv.Atoi(m[1])
	}
}
func parseID3(t *Tags, f *os.File) {
	h := make([]byte, 10)
	if _, e := f.ReadAt(h, 0); e != nil || string(h[:3]) != "ID3" {
		return
	}
	size := int(h[6]&0x7f)<<21 | int(h[7]&0x7f)<<14 | int(h[8]&0x7f)<<7 | int(h[9]&0x7f)
	b := make([]byte, size)
	if _, e := f.ReadAt(b, 10); e != nil {
		return
	}
	for i := 0; i+10 <= len(b); {
		id := string(b[i : i+4])
		n := int(binary.BigEndian.Uint32(b[i+4 : i+8]))
		if n <= 0 || i+10+n > len(b) {
			break
		}
		v := strings.TrimSpace(string(b[i+11 : i+10+n]))
		switch id {
		case "TPE1":
			t.Artist = v
		case "TPE2":
			t.AlbumArtist = v
		case "TALB":
			t.Album = v
		case "TIT2":
			t.Title = v
		case "TCON":
			t.Genre = v
		case "TRCK":
			t.TrackNumber, _ = strconv.Atoi(strings.Split(v, "/")[0])
		case "TPOS":
			t.DiscNumber, _ = strconv.Atoi(strings.Split(v, "/")[0])
		case "TYER", "TDRC":
			t.Year, _ = strconv.Atoi(v[:min(4, len(v))])
		case "APIC":
			t.EmbeddedArtwork = true
		}
		i += 10 + n
	}
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ReadCueHeader provides a cheap, deterministic cue status without splitting tracks.
func ReadCueHeader(path string) (bool, error) {
	f, e := os.Open(path)
	if e != nil {
		return false, e
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(s.Text())), "FILE ") {
			return true, nil
		}
	}
	return false, s.Err()
}

func parseMP4Tags(t *Tags, path string) {
	b, e := os.ReadFile(path)
	if e != nil {
		return
	}
	var walk func([]byte)
	walk = func(x []byte) {
		for o := 0; o+8 <= len(x); {
			n := int(binary.BigEndian.Uint32(x[o:]))
			if n < 8 || o+n > len(x) {
				return
			}
			a := x[o : o+n]
			typ := string(a[4:8])
			switch typ {
			case "moov", "udta", "ilst":
				walk(a[8:])
			case "meta":
				if n >= 12 {
					walk(a[12:])
				}
			case "\xa9nam", "\xa9ART", "aART", "\xa9alb", "\xa9gen", "\xa9day", "trkn", "disk":
				if n >= 24 && atomType(a[8:]) == "data" {
					v := string(a[24:])
					switch typ {
					case "\xa9nam":
						t.Title = v
					case "\xa9ART":
						t.Artist = v
					case "aART":
						t.AlbumArtist = v
					case "\xa9alb":
						t.Album = v
					case "\xa9gen":
						t.Genre = v
					case "\xa9day":
						t.Year, _ = strconv.Atoi(v[:min(4, len(v))])
					case "trkn":
						if n >= 28 {
							t.TrackNumber = int(binary.BigEndian.Uint16(a[26:]))
						}
					case "disk":
						if n >= 28 {
							t.DiscNumber = int(binary.BigEndian.Uint16(a[26:]))
						}
					}
				}
			}
			o += n
		}
	}
	walk(b)
}
