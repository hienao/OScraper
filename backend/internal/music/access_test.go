package music

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAccessGuardRootsAndSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	musicRoot := filepath.Join(tmp, "music")
	compatRoot := filepath.Join(tmp, "media", "music")
	outside := filepath.Join(tmp, "outside")
	for _, p := range []string{musicRoot, compatRoot, outside, filepath.Join(musicRoot, "sub")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(musicRoot, "sub", "track.mp3")
	if err := os.WriteFile(file, []byte("fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(musicRoot, "escape")); err != nil {
		t.Fatal(err)
	}
	g := NewAccessGuard([]string{musicRoot, compatRoot})
	for _, p := range []string{musicRoot, filepath.Join(musicRoot, "sub"), file, compatRoot} {
		if _, err := g.Authorize(p, true); err != nil {
			t.Errorf("authorized path %s: %v", p, err)
		}
	}
	if _, err := g.Authorize(filepath.Join(musicRoot, "sub", "..", "sub", "track.mp3"), false); err != nil {
		t.Errorf("clean path rejected: %v", err)
	}
	if _, err := g.Authorize(filepath.Join(tmp, "other"), false); err == nil {
		t.Error("root-external path accepted")
	}
	if _, err := g.Authorize(filepath.Join(musicRoot, "escape", "x.mp3"), false); err == nil {
		t.Error("symlink escape accepted")
	}
	if _, err := g.Authorize("https://example.test/music.mp3", false); err == nil {
		t.Error("remote URL accepted")
	}
	if _, err := g.Authorize(filepath.Join(musicRoot, "missing.mp3"), false); err == nil {
		t.Error("missing path accepted")
	}
}
