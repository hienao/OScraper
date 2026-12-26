package music

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// AccessGuard authorizes local music paths against configured roots. Roots and
// paths are canonicalized so symlinks cannot escape an authorized tree.
type AccessGuard struct{ roots []string }

func NewAccessGuard(roots []string) *AccessGuard {
	g := &AccessGuard{}
	for _, root := range roots {
		if abs, err := filepath.Abs(filepath.Clean(strings.TrimSpace(root))); err == nil {
			if resolved, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
				abs = resolved
			}
			g.roots = append(g.roots, filepath.Clean(abs))
		}
	}
	return g
}
func (g *AccessGuard) Roots() []string { return append([]string(nil), g.roots...) }
func (g *AccessGuard) Authorize(raw string, allowRoot bool) (string, error) {
	if raw == "" || strings.Contains(raw, "\\") || strings.Contains(raw, "\x00") || !filepath.IsAbs(raw) {
		return "", errors.New("music path must be an absolute local path")
	}
	clean := filepath.Clean(raw)
	for _, root := range g.roots {
		candidate := clean
		if resolved, resolveErr := filepath.EvalSymlinks(clean); resolveErr == nil {
			candidate = resolved
		}
		rel, err := filepath.Rel(root, candidate)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if rel == "." && !allowRoot {
			return "", errors.New("music root itself is not a file")
		}
		// Resolve existing portions and reject symlink escapes. For a new file,
		// canonicalize its existing parent and retain the final basename.
		parent := candidate
		if rel != "." {
			parent = filepath.Dir(clean)
			if _, statErr := os.Lstat(clean); statErr == nil {
				parent = clean
			}
		}
		resolved, e := filepath.EvalSymlinks(parent)
		if e != nil {
			return "", errors.New("music path does not exist")
		}
		resolved, _ = filepath.Abs(resolved)
		if resolved != root && !within(root, resolved) {
			return "", errors.New("music path is outside an authorized root")
		}
		if parent == clean || rel == "." {
			return resolved, nil
		}
		return filepath.Join(resolved, filepath.Base(clean)), nil
	}
	return "", errors.New("music path is outside authorized roots")
}
func within(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
