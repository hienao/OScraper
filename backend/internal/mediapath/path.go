// Package mediapath validates local paths shared by video and music storage.
package mediapath

import (
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

func Valid(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) != "/" && !strings.Contains(path, "\\") && !strings.Contains("/"+path+"/", "/../") && strings.IndexFunc(path, unicode.IsControl) < 0
}

// Real rejects symlinks even in the configured root's parents.
func Real(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if runtime.GOOS == "darwin" && (strings.HasPrefix(path, "/var/") || strings.HasPrefix(path, "/tmp/")) {
		return resolved == "/private"+path
	}
	return resolved == path
}
