package music

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"oscraper/internal/mediapath"
)

// AccessGuard authorizes local music paths against configured roots. Roots and
// paths are canonicalized so symlinks cannot escape an authorized tree.
type AccessGuard struct{ roots []string }

func NewAccessGuard(roots []string) *AccessGuard {
	g := &AccessGuard{}
	for _, root := range roots {
		if mediapath.Valid(root) {
			g.roots = append(g.roots, filepath.Clean(root))
		}
	}
	return g
}
func (g *AccessGuard) Roots() []string { return append([]string{}, g.roots...) }
func (g *AccessGuard) Authorize(raw string, allowRoot bool) (string, error) {
	if !mediapath.Valid(raw) {
		return "", errors.New("invalid music path")
	}
	clean := filepath.Clean(raw)
	for _, root := range g.roots {
		if !within(root, clean) {
			continue
		}
		if root == clean && !allowRoot {
			return "", errors.New("music root itself is not a file")
		}
		existing := clean
		if _, err := os.Lstat(clean); os.IsNotExist(err) && clean != root {
			existing = filepath.Dir(clean)
		}
		if !mediapath.Real(existing) {
			return "", errors.New("music path unavailable or contains a symbolic link")
		}
		return clean, nil
	}
	return "", errors.New("music path is outside authorized roots")
}

func within(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
