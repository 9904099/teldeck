//go:build !windows

package server

import (
	"os"
	"path/filepath"
)

func systemDefaultRoots() []string {
	var roots []string
	for _, androidDir := range []string{"/storage/emulated/0/Download/Teldeck", "/storage/emulated/0/Download"} {
		if info, err := os.Stat(androidDir); err == nil && info.IsDir() && canWriteTraverseDir(androidDir) {
			roots = append(roots, androidDir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, sub := range []string{"Downloads", "Desktop"} {
			candidate := filepath.Join(home, sub)
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() && canWriteTraverseDir(candidate) {
				roots = append(roots, candidate)
			}
		}
		if info, statErr := os.Stat(home); statErr == nil && info.IsDir() && canWriteTraverseDir(home) {
			roots = append(roots, home)
		}
	}
	return roots
}
