package music

import (
	"bytes"
	id3 "github.com/bogem/id3v2"
	"os"
	"path/filepath"
	"testing"
)

func TestMP3WriterRoundTrip(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "x.mp3")
	tag := id3.NewEmptyTag()
	tag.SetTitle("旧")
	tag.SetArtist("原作者")
	if _, e := os.Create(p); e != nil {
		t.Fatal(e)
	}
	var b bytes.Buffer
	if _, e := tag.WriteTo(&b); e != nil {
		t.Fatal(e)
	}
	w := NewWriter()
	want := Tags{Title: "新歌", Artist: "歌手", Album: "专辑", Genre: "Pop", Year: 2024, TrackNumber: 2}
	if e := w.Write(p, want, nil); e != nil {
		t.Fatal(e)
	}
	if got0, e0 := id3.Open(p, id3.Options{Parse: true}); e0 == nil {
		t.Log("id3", got0.Title(), got0.Artist())
	}
	if e := w.Verify(p, want); e != nil {
		t.Fatal(e)
	}
	got, e := Parse(p)
	if e != nil {
		t.Fatal(e)
	}
	if got.Title != want.Title || got.Artist != want.Artist {
		t.Fatalf("got %#v", got)
	}
}
