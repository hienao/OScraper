package music

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	if e.Title != "" && got.Title != e.Title {
		return fmt.Errorf("title verification failed")
	}
	if e.Artist != "" && got.Artist != e.Artist {
		return fmt.Errorf("artist verification failed")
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
	tag.SetGenre(t.Genre)
	if t.Year > 0 {
		tag.SetYear(fmt.Sprint(t.Year))
	}
	if t.AlbumArtist != "" {
		tag.AddTextFrame("TPE2", id3.EncodingUTF8, t.AlbumArtist)
	}
	if t.TrackNumber > 0 {
		tag.AddTextFrame("TRCK", id3.EncodingUTF8, fmt.Sprint(t.TrackNumber))
	}
	if t.DiscNumber > 0 {
		tag.AddTextFrame("TPOS", id3.EncodingUTF8, fmt.Sprint(t.DiscNumber))
	}
	if len(art) > 0 {
		tag.AddAttachedPicture(id3.PictureFrame{PictureType: id3.PTFrontCover, MimeType: "image/jpeg", Description: "cover", Encoding: id3.EncodingUTF8, Picture: art})
	}
	if !fresh {
		return tag.Save()
	}
	old, readErr := os.ReadFile(path)
	if readErr != nil {
		return readErr
	}
	var b strings.Builder
	_ = b
	tmp := path + ".tag.tmp"
	f, e := os.Create(tmp)
	if e != nil {
		return e
	}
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
func writeFLAC(path string, t Tags, art []byte) error {
	f, err := flac.ParseFile(path)
	if err != nil {
		return err
	}
	vc := flacvorbis.New()
	for _, m := range f.Meta {
		if m.Type == flac.VorbisComment {
			if old, e := flacvorbis.ParseFromMetaDataBlock(*m); e == nil {
				vc = old
			}
		}
	}
	if vc.Vendor == "" {
		vc.Vendor = "OScraper"
	}
	add := func(k, v string) {
		if v != "" {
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
	tmp := path + ".oscraper.tmp"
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
	tmp := path + ".oscraper.tmp"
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
	var walk func([]byte) ([]byte, bool)
	walk = func(in []byte) ([]byte, bool) {
		var out []byte
		changed := false
		for off := 0; off+8 <= len(in); {
			n := atomSize(in[off:])
			if n < 8 || off+n > len(in) {
				return in, false
			}
			a := in[off : off+n]
			typ := atomType(a)
			payload := a[8:]
			if typ == "ilst" {
				p := payload
				keep := []byte{}
				for x := 0; x+8 <= len(p); {
					cn := atomSize(p[x:])
					if cn < 8 || x+cn > len(p) {
						break
					}
					ct := atomType(p[x:])
					if !isKnownMP4(ct) {
						keep = append(keep, p[x:x+cn]...)
					}
					x += cn
				}
				for _, kv := range []struct{ k, v string }{{"©nam", t.Title}, {"©ART", t.Artist}, {"aART", t.AlbumArtist}, {"©alb", t.Album}, {"©day", fmt.Sprint(t.Year)}, {"©gen", t.Genre}} {
					if kv.v != "" {
						keep = append(keep, makeAtom(kv.k, dataAtom(kv.v))...)
					}
				}
				if t.TrackNumber > 0 {
					d := []byte{0, 0, 0, 0, 0, 0, 0, 0, byte(t.TrackNumber >> 8), byte(t.TrackNumber), byte(t.DiscNumber >> 8), byte(t.DiscNumber)}
					keep = append(keep, makeAtom("trkn", makeAtom("data", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, d...)))...)
				}
				if len(art) > 0 {
					keep = append(keep, makeAtom("covr", makeAtom("data", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, art...)))...)
				}
				a = makeAtom(typ, keep)
				changed = true
			} else if isContainerMP4(typ) {
				if np, ok := walk(payload); ok {
					a = makeAtom(typ, np)
					changed = true
				}
			}
			out = append(out, a...)
			off += n
		}
		return out, changed
	}
	return walk(b)
}
func isContainerMP4(t string) bool {
	switch t {
	case "moov", "udta", "meta", "ilst", "trak", "mdia", "minf", "stbl":
		return true
	}
	return false
}
func isKnownMP4(t string) bool {
	switch t {
	case "©nam", "©ART", "aART", "©alb", "©day", "©gen", "©cmt", "trkn", "covr":
		return true
	}
	return false
}
