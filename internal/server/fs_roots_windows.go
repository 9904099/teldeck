//go:build windows

package server

import (
	"os"
	"path/filepath"
)

func systemDefaultRoots() []string {
	var roots []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{"Downloads", "Desktop", "Videos"} {
			candidate := filepath.Join(home, sub)
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				roots = append(roots, candidate)
			}
		}
	}
	for drive := 'A'; drive <= 'Z'; drive++ {
		root := string([]rune{drive, ':', '\\'})
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			roots = append(roots, root)
		}
	}
	return roots
}
