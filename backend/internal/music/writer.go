package music

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	id3 "github.com/bogem/id3v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"
)

type TagWriter interface {
	Write(path string, tags Tags, artwork []byte) error
	Verify(path string, expected Tags) error
}
type Writer struct{}

func NewWriter() TagWriter { return Writer{} }
func (Writer) Write(path string, t Tags, art []byte) error {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp3":
		return writeMP3(path, t, art)
	case ".flac":
		return writeFLAC(path, t, art)
	case ".m4a", ".mp4":
		return writeM4A(path, t, art)
	default:
		return fmt.Errorf("tag writing unsupported for %s", ext)
	}
}
func (Writer) Verify(path string, e Tags) error {
	got, err := Parse(path)
	if err != nil {
		return err
	}
	if e.AlbumArtist != "" && e.AlbumArtist != got.AlbumArtist || e.Genre != "" && e.Genre != got.Genre || e.TrackNumber > 0 && e.TrackNumber != got.TrackNumber || e.DiscNumber > 0 && e.DiscNumber != got.DiscNumber {
		return errors.New("additional tag verification failed")
	}
	if e.Title != "" && got.Title != e.Title {
		return fmt.Errorf("title verification failed")
	}
	if e.Artist != "" && got.Artist != e.Artist {
		return fmt.Errorf("artist verification failed")
	}
	if e.Year != 0 && got.Year != e.Year {
		return errors.New("year verification failed")
	}
	if e.Album != "" && got.Album != e.Album {
		return errors.New("album verification failed")
	}
	return nil
}
func writeMP3(path string, t Tags, art []byte) error {
	tag, err := id3.Open(path, id3.Options{Parse: true})
	fresh := err != nil
	if fresh {
		tag = id3.NewEmptyTag()
		tag.SetVersion(4)
	}
	tag.SetTitle(t.Title)
	tag.SetArtist(t.Artist)
	tag.SetAlbum(t.Album)
	if t.Genre != "" {
		tag.SetGenre(t.Genre)
	}
	if t.Year > 0 {
		tag.SetYear(fmt.Sprint(t.Year))
	}
	if t.AlbumArtist != "" {
		tag.AddTextFrame("TPE2", id3.EncodingUTF8, t.AlbumArtist)
	}
	for key, num := range map[string]int{"TRCK": t.TrackNumber, "TPOS": t.DiscNumber} {
		if num > 0 {
			old := tag.GetTextFrame(key).Text
			value := numberTag(old, num)
			if value != old {
				tag.AddTextFrame(key, id3.EncodingUTF8, value)
			}
		}
	}
	if len(art) > 0 {
		tag.AddAttachedPicture(id3.PictureFrame{PictureType: id3.PTFrontCover, MimeType: "image/jpeg", Description: "cover", Encoding: id3.EncodingUTF8, Picture: art})
	}
	if !fresh {
		defer tag.Close()
		return tag.Save()
	}
	old, readErr := os.ReadFile(path)
	if readErr != nil {
		return readErr
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".tag-*")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if _, e = tag.WriteTo(f); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	if _, e = f.Write(old); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	if e = f.Close(); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	return os.Rename(tmp, path)
}
func numberTag(old string, n int) string {
	first, total, found := strings.Cut(old, "/")
	if current, _ := strconv.Atoi(first); current == n {
		return old
	}
	if found {
		return fmt.Sprintf("%d/%s", n, total)
	}
	return fmt.Sprint(n)
}
func writeFLAC(path string, t Tags, art []byte) error {
	f, err := flac.ParseFile(path)
	if err != nil {
		return err
	}
	vc := flacvorbis.New()
	for _, m := range f.Meta {
		if m.Type == flac.VorbisComment {
			old, e := flacvorbis.ParseFromMetaDataBlock(*m)
			if e != nil {
				return e
			}
			vc = old
		}
	}
	if vc.Vendor == "" {
		vc.Vendor = "OScraper"
	}
	add := func(k, v string) {
		if v != "" {
			if values, _ := vc.Get(k); len(values) > 0 {
				old := values[len(values)-1]
				if k == "TRACKNUMBER" {
					v = numberTag(old, t.TrackNumber)
				}
				if k == "DISCNUMBER" {
					v = numberTag(old, t.DiscNumber)
				}
				if old == v || k == "DATE" && dateYear(old) == t.Year {
					return
				}
			}
			keep := vc.Comments[:0]
			for _, line := range vc.Comments {
				key, _, _ := strings.Cut(line, "=")
				if !strings.EqualFold(key, k) {
					keep = append(keep, line)
				}
			}
			vc.Comments = keep
			_ = vc.Add(k, v)
		}
	}
	add("TITLE", t.Title)
	add("ARTIST", t.Artist)
	add("ALBUM", t.Album)
	add("ALBUMARTIST", t.AlbumArtist)
	add("GENRE", t.Genre)
	if t.Year > 0 {
		add("DATE", fmt.Sprint(t.Year))
	}
	if t.TrackNumber > 0 {
		add("TRACKNUMBER", fmt.Sprint(t.TrackNumber))
	}
	if t.DiscNumber > 0 {
		add("DISCNUMBER", fmt.Sprint(t.DiscNumber))
	}
	block := vc.Marshal()
	found := false
	for i, m := range f.Meta {
		if m.Type == flac.VorbisComment {
			f.Meta[i] = &block
			found = true
		}
	}
	if !found {
		f.Meta = append(f.Meta, &block)
	}
	if len(art) > 0 {
		pb := new(bytes.Buffer)
		binary.Write(pb, binary.BigEndian, uint32(3))
		binary.Write(pb, binary.BigEndian, uint32(0))
		binary.Write(pb, binary.BigEndian, uint32(len("image/jpeg")))
		pb.WriteString("image/jpeg")
		binary.Write(pb, binary.BigEndian, uint32(0))
		binary.Write(pb, binary.BigEndian, uint32(0))
		binary.Write(pb, binary.BigEndian, uint32(0))
		binary.Write(pb, binary.BigEndian, uint32(0))
		binary.Write(pb, binary.BigEndian, uint32(len(art)))
		pb.Write(art)
		f.Meta = append(f.Meta, &flac.MetaDataBlock{Type: flac.Picture, Data: pb.Bytes()})
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".oscraper-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err = file.Close(); err != nil {
		return err
	}
	if err = f.Save(tmp); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

var ErrUnsupportedTagFormat = errors.New("unsupported tag format")

// writeM4A updates the iTunes ilst atom while retaining unknown atoms and media payloads.
func writeM4A(path string, t Tags, art []byte) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, changed := rewriteMP4Atoms(b, t, art)
	if !changed {
		return fmt.Errorf("m4a ilst atom not found or malformed")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".oscraper-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.WriteFile(tmp, out, 0600); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
func atomSize(b []byte) int {
	if len(b) < 8 {
		return 0
	}
	n := int(binary.BigEndian.Uint32(b))
	if n == 1 && len(b) >= 16 {
		return int(binary.BigEndian.Uint64(b[8:16]))
	}
	if n == 0 {
		return len(b)
	}
	return n
}
func atomType(b []byte) string {
	if len(b) < 8 {
		return ""
	}
	return string(b[4:8])
}
func makeAtom(typ string, payload []byte) []byte {
	b := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	copy(b[4:8], typ)
	copy(b[8:], payload)
	return b
}
func dataAtom(s string) []byte {
	return makeAtom("data", append([]byte{0, 0, 0, 1, 0, 0, 0, 0}, []byte(s)...))
}
func rewriteMP4Atoms(b []byte, t Tags, art []byte) ([]byte, bool) {
	// Leave chunk offsets intact when a fast-start file has moov before mdat.
	var out, moov []byte
	for len(b) > 0 {
		n := atomSize(b)
		if n < 8 || n > len(b) || binary.BigEndian.Uint32(b) == 0 {
			return nil, false
		}
		a := b[:n]
		b = b[n:]
		if atomType(a) == "moov" {
			if moov != nil {
				return nil, false
			}
			body, ok := rewriteMetadata(a[8:], t, art, "moov")
			if !ok {
				return nil, false
			}
			moov = makeAtom("moov", body)
			if len(b) > 0 {
				out = append(out, makeAtom("free", make([]byte, n-8))...)
			}
		} else {
			out = append(out, a...)
		}
	}
	return append(out, moov...), moov != nil
}
func rewriteMetadata(b []byte, t Tags, art []byte, parent string) ([]byte, bool) {
	var out []byte
	changed := false
	fields := []struct{ k, v string }{{"\xa9nam", t.Title}, {"\xa9ART", t.Artist}, {"\xa9alb", t.Album}, {"\xa9day", ""}, {"aART", t.AlbumArtist}, {"\xa9gen", t.Genre}}
	if t.Year > 0 {
		fields[3].v = fmt.Sprint(t.Year)
	}
	numbers := map[string]int{"trkn": t.TrackNumber, "disk": t.DiscNumber}
	for len(b) > 0 {
		n := atomSize(b)
		if n < 8 || n > len(b) {
			return nil, false
		}
		a := b[:n]
		b = b[n:]
		typ := atomType(a)
		if parent == "ilst" {
			if num := numbers[typ]; num > 0 {
				if len(a) < 28 || atomType(a[8:]) != "data" {
					return nil, false
				}
				a = bytes.Clone(a)
				binary.BigEndian.PutUint16(a[26:], uint16(num))
				delete(numbers, typ)
			}
			for i, f := range fields {
				if f.k == typ && f.v != "" {
					if typ == "\xa9day" && n >= 28 && dateYear(string(a[24:])) == t.Year {
						fields[i].v = ""
						continue
					}
					a = nil
				}
			}
			if typ == "covr" && len(art) > 0 {
				a = nil
			}
		} else if (parent == "moov" && typ == "udta") || (parent == "udta" && typ == "meta") || (parent == "meta" && typ == "ilst") {
			start := 8
			if typ == "meta" {
				start = 12
			}
			if n < start {
				return nil, false
			}
			body, ok := rewriteMetadata(a[start:], t, art, typ)
			if !ok {
				return nil, false
			}
			a = makeAtom(typ, append(bytes.Clone(a[8:start]), body...))
			changed = true
		}
		out = append(out, a...)
	}
	if parent == "ilst" {
		for typ, num := range numbers {
			if num > 0 {
				data := make([]byte, 16)
				binary.BigEndian.PutUint16(data[10:], uint16(num))
				out = append(out, makeAtom(typ, makeAtom("data", data))...)
			}
		}
		for _, f := range fields {
			if f.v != "" {
				out = append(out, makeAtom(f.k, dataAtom(f.v))...)
			}
		}
		if len(art) > 0 {
			out = append(out, makeAtom("covr", makeAtom("data", append([]byte{0, 0, 0, 13, 0, 0, 0, 0}, art...)))...)
		}
		changed = true
	}
	return out, changed
}
