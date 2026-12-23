package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
)

const downloadDirectorySetting = "download_directory"
const downloadRootSetting = "download_root"
const customDownloadRootsSetting = "custom_download_roots"
const downloadTrashDirectory = ".teldeck-trash"
const downloadDeletionJournal = "deletion-journal.json"

var downloadDeletionMu sync.Mutex

type downloadDirectoryList struct {
	Selected     string   `json:"selected"`
	Directories  []string `json:"directories"`
	Root         string   `json:"root"`
	Roots        []string `json:"roots"`
	FnOS         bool     `json:"fnos"`
	AllowAnyRoot bool     `json:"allow_any_root"`
	Platform     string   `json:"platform"`
}

type downloadDirectoryEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	HasChildren bool   `json:"has_children"`
	Writable    bool   `json:"writable"`
}

type downloadDirectoryChildren struct {
	Root              string                   `json:"root"`
	Path              string                   `json:"path"`
	Writable          bool                     `json:"writable"`
	Items             []downloadDirectoryEntry `json:"items"`
	SkippedUnreadable int                      `json:"skipped_unreadable,omitempty"`
}

type downloadFile struct {
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
	MIMEType   string    `json:"mime_type"`
	URL        string    `json:"url"`
}

func registerLibraryRoutes(mux *http.ServeMux, deps Dependencies) {
	mux.HandleFunc("GET /api/download-directories", func(w http.ResponseWriter, r *http.Request) {
		writeDownloadDirectories(w, r, deps)
	})
	mux.HandleFunc("GET /api/download-directories/children", func(w http.ResponseWriter, r *http.Request) {
		writeDownloadDirectoryChildren(w, r, deps)
	})
	mux.HandleFunc("POST /api/download-directories/roots", func(w http.ResponseWriter, r *http.Request) {
		if !deps.AllowAnyDownloadRoot {
			writeError(w, http.StatusForbidden, fmt.Errorf("custom host directories are disabled in sandboxed mode"))
			return
		}
		var body struct {
			Path   string `json:"path"`
			Select bool   `json:"select"`
			Create bool   `json:"create"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		canonical, err := registerCustomDownloadRoot(r.Context(), deps, body.Path, body.Create)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if body.Select {
			if oldRoot, oldErr := activeDownloadRoot(r.Context(), deps); oldErr == nil && oldRoot != canonical {
				_ = recoverDownloadTrash(r.Context(), oldRoot, deps.Queue)
			}
			if err := deps.Queue.SetSetting(r.Context(), downloadRootSetting, canonical); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if err := deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, ""); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		roots, _ := allowedDownloadRoots(r.Context(), deps)
		writeJSON(w, http.StatusCreated, map[string]any{"root": canonical, "roots": roots})
	})
	mux.HandleFunc("POST /api/download-directories", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Root string `json:"root"`
			Path string `json:"path"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		root, ok := requestDownloadRootForWrite(w, r, deps, body.Root)
		if !ok {
			return
		}
		target, relative, err := resolveDownloadPath(root, body.Path)
		if err != nil || relative == "" || reservedDownloadPath(relative) {
			if err == nil {
				if relative == "" {
					err = fmt.Errorf("directory path is required")
				} else {
					err = fmt.Errorf("directory path is reserved")
				}
			}
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := os.MkdirAll(target, 0o750); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		if verified, _, verifyErr := resolveDownloadPath(root, relative); verifyErr != nil || verified != target {
			writeError(w, http.StatusConflict, fmt.Errorf("created directory failed safety verification"))
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"path": relative})
	})
	mux.HandleFunc("PUT /api/download-directories/selection", func(w http.ResponseWriter, r *http.Request) {
		updateSelectedDownloadDirectory(w, r, deps)
	})
	mux.HandleFunc("DELETE /api/download-directories", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Root string `json:"root"`
			Path string `json:"path"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		root, ok := requestDownloadRootForWrite(w, r, deps, body.Root)
		if !ok {
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		target, relative, err := resolveDownloadPath(root, body.Path)
		if err != nil || relative == "" || reservedDownloadPath(relative) {
			if err == nil {
				if relative == "" {
					err = fmt.Errorf("root download directory cannot be deleted")
				} else {
					err = fmt.Errorf("directory path is reserved")
				}
			}
			writeError(w, http.StatusBadRequest, err)
			return
		}
		selected, err := deps.Queue.GetSetting(r.Context(), downloadDirectorySetting)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, task := range tasks {
			taskTarget, targetErr := filepath.Abs(task.TargetPath)
			if targetErr != nil {
				writeError(w, http.StatusInternalServerError, targetErr)
				return
			}
			relativeTask, relErr := filepath.Rel(target, taskTarget)
			if relErr == nil && relativeTask != ".." && !strings.HasPrefix(relativeTask, ".."+string(filepath.Separator)) {
				writeError(w, http.StatusConflict, fmt.Errorf("directory is referenced by download tasks"))
				return
			}
		}
		if err := os.Remove(target); err != nil {
			writeError(w, http.StatusConflict, fmt.Errorf("directory must exist and be empty: %w", err))
			return
		}
		if selected == relative {
			activeRoot, activeErr := activeDownloadRoot(r.Context(), deps)
			if activeErr == nil && activeRoot == root {
				if err := deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, ""); err != nil {
					writeError(w, http.StatusInternalServerError, err)
					return
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/download-files", func(w http.ResponseWriter, r *http.Request) {
		root, ok := requestDownloadRoot(w, r, deps)
		if !ok {
			return
		}
		downloadDeletionMu.Lock()
		recoveryErr := recoverDownloadTrash(r.Context(), root, deps.Queue)
		downloadDeletionMu.Unlock()
		if recoveryErr != nil {
			writeError(w, http.StatusInternalServerError, recoveryErr)
			return
		}
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		files, err := listCompletedDownloadFiles(root, tasks)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, files)
	})
	mux.HandleFunc("GET /api/download-files/content", func(w http.ResponseWriter, r *http.Request) {
		root, ok := requestDownloadRoot(w, r, deps)
		if !ok {
			return
		}
		target, _, err := resolveDownloadPath(root, r.URL.Query().Get("path"))
		if err != nil || strings.HasSuffix(strings.ToLower(target), ".part") {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid file path"))
			return
		}
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		completed, active := taskOwnership(tasks, target)
		if !completed || active {
			writeError(w, http.StatusNotFound, fmt.Errorf("completed downloaded file not found"))
			return
		}
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			writeError(w, http.StatusNotFound, fmt.Errorf("downloaded file not found"))
			return
		}
		w.Header().Set("Content-Disposition", contentDisposition("inline", filepath.Base(target)))
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		http.ServeFile(w, r, target)
	})
	mux.HandleFunc("DELETE /api/download-files", func(w http.ResponseWriter, r *http.Request) {
		root, ok := requestDownloadRoot(w, r, deps)
		if !ok {
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		if err := recoverDownloadTrash(r.Context(), root, deps.Queue); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		var body struct {
			Paths []string `json:"paths"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if len(body.Paths) == 0 || len(body.Paths) > 1000 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("select 1 to 1000 downloaded files"))
			return
		}
		targets := make([]string, 0, len(body.Paths))
		seen := map[string]struct{}{}
		for _, relative := range body.Paths {
			target, _, resolveErr := resolveDownloadPath(root, relative)
			if resolveErr != nil || strings.HasSuffix(strings.ToLower(target), ".part") {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid downloaded file path %q", relative))
				return
			}
			if _, duplicate := seen[target]; duplicate {
				continue
			}
			seen[target] = struct{}{}
			targets = append(targets, target)
		}
		unlockTargets := downloadguard.LockMany(targets)
		defer unlockTargets()

		// Download workers hold the same target lock while publishing files and
		// marking tasks completed, so this fresh ownership read cannot go stale.
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		completedIDs := map[string]struct{}{}
		for _, target := range targets {
			targetCompleted := false
			info, statErr := os.Lstat(target)
			if statErr != nil || !info.Mode().IsRegular() {
				writeError(w, http.StatusNotFound, fmt.Errorf("downloaded file not found: %s", filepath.Base(target)))
				return
			}
			for _, task := range tasks {
				taskTarget, targetErr := filepath.Abs(task.TargetPath)
				if targetErr != nil {
					writeError(w, http.StatusInternalServerError, targetErr)
					return
				}
				if taskTarget == target && task.Status != queue.StatusCompleted {
					writeError(w, http.StatusConflict, fmt.Errorf("active download cannot be deleted: %s", filepath.Base(target)))
					return
				}
				if taskTarget == target && task.Status == queue.StatusCompleted {
					completedIDs[task.ID] = struct{}{}
					targetCompleted = true
				}
			}
			if !targetCompleted {
				writeError(w, http.StatusConflict, fmt.Errorf("only completed downloaded files can be deleted: %s", filepath.Base(target)))
				return
			}
		}
		if len(completedIDs) == 0 {
			writeError(w, http.StatusConflict, fmt.Errorf("only completed downloaded files can be deleted"))
			return
		}
		ids := make([]string, 0, len(completedIDs))
		for id := range completedIDs {
			ids = append(ids, id)
		}
		staged, err := stageDownloadFiles(root, targets)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		if err := deps.Queue.DeleteCompleted(r.Context(), ids); err != nil {
			if restoreErr := restoreStagedDownloads(staged); restoreErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("metadata deletion failed and downloaded files could not be restored: %v; restore: %w", err, restoreErr))
				return
			}
			if finishErr := finishDeletionJournal(root); finishErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("metadata deletion failed; downloaded files were restored but recovery journal cleanup failed: %v; cleanup: %w", err, finishErr))
				return
			}
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		cleanupPending := 0
		for _, file := range staged {
			if err := os.Remove(file.staged); err != nil && !errors.Is(err, os.ErrNotExist) {
				cleanupPending++
			}
		}
		if cleanupPending == 0 {
			if err := finishDeletionJournal(root); err != nil {
				cleanupPending++
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": len(staged), "cleanup_pending": cleanupPending})
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/media/{message}/content", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		messageID, ok := pathInt64(w, r, "message")
		if !ok {
			return
		}
		thumbnail, _ := strconv.ParseBool(r.URL.Query().Get("thumbnail"))
		local, name, contentType, err := openLocalMedia(r.Context(), deps, r.PathValue("account"), chatID, messageID, thumbnail)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if local != nil {
			defer local.Close()
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Content-Disposition", contentDisposition("inline", name))
			w.Header().Set("Cache-Control", "private, max-age=300")
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
			info, statErr := local.Stat()
			if statErr != nil {
				writeError(w, http.StatusInternalServerError, statErr)
				return
			}
			http.ServeContent(w, r, name, info.ModTime(), local)
			return
		}
		opener, ok := deps.Telegram.(MediaOpener)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("media preview is unavailable"))
			return
		}
		content, name, contentType, err := opener.OpenMedia(r.Context(), r.PathValue("account"), chatID, messageID, thumbnail)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.Header().Set("Content-Disposition", contentDisposition("inline", name))
		w.Header().Set("Cache-Control", "private, max-age=300")
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		http.ServeContent(w, r, name, time.Time{}, content)
	})
}

func writeDownloadDirectories(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	selected, err := deps.Queue.GetSetting(r.Context(), downloadDirectorySetting)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	root, err := activeDownloadRoot(r.Context(), deps)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	roots, _ := allowedDownloadRoots(r.Context(), deps)
	fnosMode := deps.DownloadRoots != nil
	if r.URL.Query().Get("mode") == "roots" || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Directory-Mode")), "roots") {
		writeJSON(w, http.StatusOK, downloadDirectoryList{Selected: selected, Directories: []string{}, Root: root, Roots: roots, FnOS: fnosMode, AllowAnyRoot: deps.AllowAnyDownloadRoot, Platform: runtime.GOOS})
		return
	}
	directories, err := listDownloadDirectories(root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, downloadDirectoryList{Selected: selected, Directories: directories, Root: root, Roots: roots, FnOS: fnosMode, AllowAnyRoot: deps.AllowAnyDownloadRoot, Platform: runtime.GOOS})
}

func writeDownloadDirectoryChildren(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	requestedRoot := strings.TrimSpace(r.URL.Query().Get("root"))
	var (
		root string
		err  error
	)
	if requestedRoot == "" {
		root, err = activeDownloadRoot(r.Context(), deps)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
	} else {
		roots, listErr := allowedDownloadRoots(r.Context(), deps)
		if listErr != nil {
			writeError(w, http.StatusConflict, fmt.Errorf("cannot verify download directory authorization: %w", listErr))
			return
		}
		found := false
		for _, candidate := range roots {
			if candidate == requestedRoot {
				root = candidate
				found = true
				break
			}
		}
		if !found && deps.AllowAnyDownloadRoot {
			if canonical, regErr := registerCustomDownloadRoot(r.Context(), deps, requestedRoot, false); regErr == nil {
				root = canonical
				found = true
			}
		}
		if !found {
			if deps.DownloadRoots != nil {
				writeError(w, http.StatusBadRequest, fmt.Errorf("fnOS directory is not authorized for this application"))
			} else {
				writeError(w, http.StatusBadRequest, fmt.Errorf("download directory is not authorized"))
			}
			return
		}
	}
	target, relative, err := resolveDownloadPath(root, r.URL.Query().Get("path"))
	if err != nil || reservedDownloadPath(relative) {
		if err == nil {
			err = fmt.Errorf("directory path is reserved")
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if relative == "" {
		if err := os.MkdirAll(target, 0o750); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusNotFound, fmt.Errorf("download directory not found"))
		return
	}
	entries, skipped, err := listDirectoryChildren(relative, target)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, fmt.Errorf("download directory is not readable"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writable := canWriteTraverseDir(target)
	writeJSON(w, http.StatusOK, downloadDirectoryChildren{
		Root:              root,
		Path:              relative,
		Writable:          writable,
		Items:             entries,
		SkippedUnreadable: skipped,
	})
}

func requestDownloadRootForWrite(w http.ResponseWriter, r *http.Request, deps Dependencies, requestedRoot string) (string, bool) {
	requestedRoot = strings.TrimSpace(requestedRoot)
	if requestedRoot == "" {
		return requestDownloadRoot(w, r, deps)
	}
	root, err := selectDownloadRoot(r.Context(), deps, requestedRoot)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return "", false
	}
	return root, true
}

func listDirectoryChildren(relative, target string) ([]downloadDirectoryEntry, int, error) {
	raw, err := os.ReadDir(target)
	if err != nil {
		return nil, 0, err
	}
	items := make([]downloadDirectoryEntry, 0)
	skipped := 0
	for _, entry := range raw {
		name := entry.Name()
		if name == downloadTrashDirectory {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		subTarget := filepath.Join(target, name)
		if !canReadTraverseDir(subTarget) {
			skipped++
			continue
		}
		subRel := name
		if relative != "" {
			subRel = relative + "/" + name
		}
		items = append(items, downloadDirectoryEntry{
			Name:        name,
			Path:        subRel,
			HasChildren: dirHasReadableSubdir(subTarget),
			Writable:    canWriteTraverseDir(subTarget),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		li, lj := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].Name < items[j].Name
	})
	return items, skipped, nil
}

func dirHasReadableSubdir(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	entries, err := f.ReadDir(256)
	for _, entry := range entries {
		if entry.Name() == downloadTrashDirectory || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		if canReadTraverseDir(filepath.Join(dir, entry.Name())) {
			return true
		}
	}
	// If there are more than 256 entries and none of the first 256 was a subdir,
	// avoid scanning tens of thousands of media files just for a chevron hint.
	return err == nil && len(entries) == 256
}

func updateSelectedDownloadDirectory(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	var body struct {
		Path string `json:"path"`
		Root string `json:"root"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	downloadDeletionMu.Lock()
	defer downloadDeletionMu.Unlock()
	root, err := activeDownloadRoot(r.Context(), deps)
	if body.Root != "" && body.Root != root {
		if err := recoverDownloadTrash(r.Context(), root, deps.Queue); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		root, err = selectDownloadRoot(r.Context(), deps, body.Root)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	target, relative, err := resolveDownloadPath(root, body.Path)
	if err != nil || reservedDownloadPath(relative) {
		if err == nil {
			err = fmt.Errorf("directory path is reserved")
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusNotFound, fmt.Errorf("download directory not found"))
		return
	}
	if body.Root != "" {
		if deps.AllowAnyDownloadRoot {
			if err = deps.Queue.SetSetting(r.Context(), downloadRootSetting, root); err == nil {
				err = deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, relative)
			}
		} else {
			err = deps.Queue.SetDownloadLocationUnlessActive(r.Context(), downloadRootSetting, root, downloadDirectorySetting, relative)
		}
	} else {
		err = deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, relative)
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func openLocalMedia(ctx context.Context, deps Dependencies, accountID string, chatID, messageID int64, thumbnail bool) (*os.File, string, string, error) {
	if thumbnail {
		return nil, "", "", nil
	}
	roots, err := allowedDownloadRoots(ctx, deps)
	if err != nil || len(roots) == 0 {
		return nil, "", "", err
	}
	media, err := deps.Catalog.GetMedia(ctx, accountID, chatID, messageID)
	if err != nil {
		return nil, "", "", nil
	}

	tasks, err := deps.Queue.List(ctx)
	if err != nil {
		return nil, "", "", err
	}
	for _, task := range tasks {
		if task.Status != queue.StatusCompleted || task.AccountID != accountID || task.ChatID != chatID || task.MessageID != messageID {
			continue
		}
		absoluteTarget, targetErr := filepath.Abs(task.TargetPath)
		if targetErr != nil {
			continue
		}
		var resolvedTarget string
		for _, root := range roots {
			absoluteRoot, rootErr := filepath.Abs(root)
			if rootErr != nil {
				continue
			}
			relative, relErr := filepath.Rel(absoluteRoot, absoluteTarget)
			if relErr != nil {
				continue
			}
			target, _, resolveErr := resolveDownloadPath(root, filepath.ToSlash(relative))
			if resolveErr == nil && target == absoluteTarget {
				resolvedTarget = target
				break
			}
		}
		if resolvedTarget == "" {
			continue
		}
		_, active := taskOwnership(tasks, resolvedTarget)
		if active {
			continue
		}
		info, statErr := os.Lstat(resolvedTarget)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		file, openErr := os.Open(resolvedTarget)
		if openErr != nil {
			return nil, "", "", openErr
		}
		contentType := media.MIMEType
		if contentType == "" {
			contentType = mime.TypeByExtension(filepath.Ext(resolvedTarget))
		}
		return file, filepath.Base(resolvedTarget), contentType, nil
	}
	return nil, "", "", nil
}

func selectedDownloadDirectory(ctx context.Context, deps Dependencies) (string, error) {
	relative, err := deps.Queue.GetSetting(ctx, downloadDirectorySetting)
	if err != nil {
		return "", err
	}
	if reservedDownloadPath(relative) {
		return "", fmt.Errorf("selected download directory is reserved")
	}
	root, err := activeDownloadRoot(ctx, deps)
	if err != nil {
		return "", err
	}
	target, _, err := resolveDownloadPath(root, relative)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(target, 0o750); err != nil {
		return "", err
	}
	return target, nil
}

func requestDownloadRoot(w http.ResponseWriter, r *http.Request, deps Dependencies) (string, bool) {
	root, err := activeDownloadRoot(r.Context(), deps)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return "", false
	}
	return root, true
}

func RecoverActiveDownloadDeletions(ctx context.Context, deps Dependencies) error {
	root, err := activeDownloadRoot(ctx, deps)
	if err != nil {
		return err
	}
	return RecoverDownloadDeletions(ctx, root, deps.Queue)
}

func loadSavedCustomRoots(ctx context.Context, store *queue.Store) []string {
	if store == nil {
		return nil
	}
	raw, err := store.GetSetting(ctx, customDownloadRootsSetting)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var saved []string
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return nil
	}
	return saved
}

func registerCustomDownloadRoot(ctx context.Context, deps Dependencies, rawPath string, create bool) (string, error) {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" || strings.ContainsRune(cleaned, 0) {
		return "", fmt.Errorf("directory path is required")
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return "", fmt.Errorf("invalid directory path: %w", err)
	}
	if create {
		if mkErr := os.MkdirAll(absPath, 0o750); mkErr != nil {
			return "", fmt.Errorf("cannot create directory: %w", mkErr)
		}
	}
	linfo, err := os.Lstat(absPath)
	if err != nil {
		return "", fmt.Errorf("directory does not exist: %w", err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("symbolic link root directories are not allowed")
	}
	canonical, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("cannot resolve directory: %w", err)
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("path is not a directory")
	}
	if err := checkWriteTraverseDir(canonical); err != nil {
		return "", fmt.Errorf("directory is not writable by the application")
	}
	if deps.Queue != nil {
		saved := loadSavedCustomRoots(ctx, deps.Queue)
		exists := false
		for _, item := range saved {
			if item == canonical {
				exists = true
				break
			}
		}
		if !exists {
			saved = append(saved, canonical)
			if encoded, mErr := json.Marshal(saved); mErr == nil {
				_ = deps.Queue.SetSetting(ctx, customDownloadRootsSetting, string(encoded))
			}
		}
	}
	return canonical, nil
}

func allowedDownloadRoots(ctx context.Context, deps Dependencies) ([]string, error) {
	primary, err := filepath.Abs(deps.DownloadDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(primary, 0o750); err != nil {
		return nil, err
	}
	roots := []string{primary}
	seen := map[string]bool{primary: true}
	addCandidate := func(candidate string, allowSymlinkParent bool) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || !filepath.IsAbs(candidate) {
			return
		}
		canonical, evalErr := filepath.EvalSymlinks(candidate)
		if evalErr != nil {
			return
		}
		if !allowSymlinkParent && canonical != candidate {
			return
		}
		info, statErr := os.Stat(canonical)
		if statErr != nil || !info.IsDir() || seen[canonical] {
			return
		}
		seen[canonical] = true
		roots = append(roots, canonical)
	}
	if deps.DownloadRoots != nil {
		paths, sharedErr := deps.DownloadRoots.SharedAccessibleFolders(ctx)
		if sharedErr == nil {
			for _, candidate := range paths {
				addCandidate(candidate, false)
			}
		}
	}
	if deps.AllowAnyDownloadRoot {
		if deps.Queue != nil {
			if current, curErr := deps.Queue.GetSetting(ctx, downloadRootSetting); curErr == nil && current != "" {
				addCandidate(current, true)
			}
			for _, custom := range loadSavedCustomRoots(ctx, deps.Queue) {
				addCandidate(custom, true)
			}
		}
		for _, sysRoot := range systemDefaultRoots() {
			addCandidate(sysRoot, true)
		}
	}
	if len(roots) > 1 && !deps.AllowAnyDownloadRoot {
		sort.Strings(roots[1:])
	}
	return roots, nil
}

func activeDownloadRoot(ctx context.Context, deps Dependencies) (string, error) {
	selected, err := deps.Queue.GetSetting(ctx, downloadRootSetting)
	if err != nil {
		return "", err
	}
	primary, err := filepath.Abs(deps.DownloadDir)
	if err != nil {
		return "", err
	}
	if selected == "" || selected == primary {
		return primary, nil
	}
	roots, err := allowedDownloadRoots(ctx, deps)
	if err != nil {
		return "", fmt.Errorf("cannot verify selected download directory: %w", err)
	}
	for _, root := range roots {
		if root == selected {
			return root, nil
		}
	}
	if deps.AllowAnyDownloadRoot {
		if canonical, regErr := registerCustomDownloadRoot(ctx, deps, selected, false); regErr == nil {
			return canonical, nil
		}
	}
	if deps.DownloadRoots != nil {
		return "", fmt.Errorf("selected fnOS directory is no longer authorized")
	}
	return "", fmt.Errorf("selected download directory is no longer available")
}

func selectDownloadRoot(ctx context.Context, deps Dependencies, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	roots, err := allowedDownloadRoots(ctx, deps)
	if err != nil {
		return "", fmt.Errorf("cannot verify download directory authorization: %w", err)
	}
	for _, root := range roots {
		if root == requested {
			if err := checkWriteTraverseDir(root); err != nil {
				if deps.DownloadRoots != nil {
					return "", fmt.Errorf("fnOS directory is not writable by the application")
				}
				return "", fmt.Errorf("download directory is not writable by the application")
			}
			return root, nil
		}
	}
	if deps.AllowAnyDownloadRoot {
		return registerCustomDownloadRoot(ctx, deps, requested, false)
	}
	if deps.DownloadRoots != nil {
		return "", fmt.Errorf("fnOS directory is not authorized for this application")
	}
	return "", fmt.Errorf("download directory is not authorized for this application")
}

func reservedDownloadPath(relative string) bool {
	return relative == downloadTrashDirectory || strings.HasPrefix(relative, downloadTrashDirectory+"/")
}

func resolveDownloadPath(root, raw string) (string, string, error) {
	if strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") {
		return "", "", fmt.Errorf("invalid path")
	}
	relative := path.Clean(strings.TrimSpace(raw))
	if relative == "." {
		relative = ""
	}
	if path.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", "", fmt.Errorf("path must stay inside the download directory")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	target := filepath.Join(absoluteRoot, filepath.FromSlash(relative))
	check, err := filepath.Rel(absoluteRoot, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path must stay inside the download directory")
	}
	current := absoluteRoot
	if relative != "" {
		for _, component := range strings.Split(relative, "/") {
			current = filepath.Join(current, component)
			info, statErr := os.Lstat(current)
			if errors.Is(statErr, os.ErrNotExist) {
				break
			}
			if statErr != nil {
				return "", "", statErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", "", fmt.Errorf("symbolic links are not allowed in download paths")
			}
		}
	}
	return target, filepath.ToSlash(relative), nil
}

func listDownloadDirectories(root string) ([]string, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	directories := []string{""}
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if current != root && errors.Is(err, fs.ErrPermission) {
				relative, relErr := filepath.Rel(root, current)
				if relErr != nil {
					return relErr
				}
				relative = filepath.ToSlash(relative)
				kept := directories[:0]
				for _, directory := range directories {
					if directory != relative && !strings.HasPrefix(directory, relative+"/") {
						kept = append(kept, directory)
					}
				}
				directories = kept
				return filepath.SkipDir
			}
			return err
		}
		if current == root {
			return nil
		}
		if entry.IsDir() && entry.Name() == downloadTrashDirectory {
			return filepath.SkipDir
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		directories = append(directories, filepath.ToSlash(relative))
		return nil
	})
	sort.Strings(directories)
	return directories, err
}

func listCompletedDownloadFiles(root string, tasks []queue.Task) ([]downloadFile, error) {
	files := []downloadFile{}
	seen := map[string]struct{}{}
	for _, task := range tasks {
		if task.Status != queue.StatusCompleted || strings.HasSuffix(strings.ToLower(task.TargetPath), ".part") {
			continue
		}
		target, relative, err := resolveDownloadPath(root, task.TargetPath)
		if err != nil {
			absoluteRoot, rootErr := filepath.Abs(root)
			absoluteTarget, targetErr := filepath.Abs(task.TargetPath)
			if rootErr != nil || targetErr != nil {
				continue
			}
			relativePath, relErr := filepath.Rel(absoluteRoot, absoluteTarget)
			if relErr != nil {
				continue
			}
			target, relative, err = resolveDownloadPath(root, filepath.ToSlash(relativePath))
			if err != nil {
				continue
			}
		}
		if _, duplicate := seen[target]; duplicate {
			continue
		}
		_, active := taskOwnership(tasks, target)
		if active {
			continue
		}
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		seen[target] = struct{}{}
		files = append(files, downloadFile{Path: relative, Name: filepath.Base(target), Size: info.Size(), ModifiedAt: info.ModTime(), MIMEType: mime.TypeByExtension(filepath.Ext(target)), URL: "/api/download-files/content?path=" + url.QueryEscape(relative)})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModifiedAt.After(files[j].ModifiedAt) })
	return files, nil
}

func taskOwnership(tasks []queue.Task, target string) (completed, active bool) {
	for _, task := range tasks {
		taskTarget, err := filepath.Abs(task.TargetPath)
		if err == nil && taskTarget == target {
			if task.Status == queue.StatusCompleted {
				completed = true
			} else {
				active = true
			}
		}
		taskTemp, err := filepath.Abs(task.TempPath)
		if err == nil && taskTemp == target {
			active = true
		}
	}
	return completed, active
}

type stagedDownload struct {
	original string
	staged   string
}

type deletionJournal struct {
	Version int                    `json:"version"`
	Entries []deletionJournalEntry `json:"entries"`
}

type deletionJournalEntry struct {
	Original string `json:"original"`
	Staged   string `json:"staged"`
}

func stageDownloadFiles(root string, targets []string) ([]stagedDownload, error) {
	trash, _, err := resolveDownloadPath(root, downloadTrashDirectory)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Lstat(trash); statErr == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return nil, fmt.Errorf("download deletion staging path is unavailable")
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return nil, fmt.Errorf("prepare downloaded file deletion: %w", err)
	}
	staged := make([]stagedDownload, 0, len(targets))
	for _, target := range targets {
		placeholder, err := os.CreateTemp(trash, "delete-*")
		if err != nil {
			return nil, fmt.Errorf("prepare downloaded file deletion: %w", err)
		}
		stagedPath := placeholder.Name()
		if closeErr := placeholder.Close(); closeErr != nil {
			_ = os.Remove(stagedPath)
			return nil, fmt.Errorf("prepare downloaded file deletion: %w", closeErr)
		}
		if err := os.Remove(stagedPath); err != nil {
			return nil, fmt.Errorf("prepare downloaded file deletion: %w", err)
		}
		staged = append(staged, stagedDownload{original: target, staged: stagedPath})
	}
	if err := writeDeletionJournal(root, staged); err != nil {
		return nil, err
	}
	for _, file := range staged {
		if err := os.Rename(file.original, file.staged); err != nil {
			if restoreErr := restoreStagedDownloads(staged); restoreErr == nil {
				_ = finishDeletionJournal(root)
			}
			return nil, fmt.Errorf("prepare downloaded file deletion: %w", err)
		}
	}
	if err := syncDirectory(trash); err != nil {
		if restoreErr := restoreStagedDownloads(staged); restoreErr == nil {
			_ = finishDeletionJournal(root)
		}
		return nil, fmt.Errorf("persist downloaded file deletion: %w", err)
	}
	return staged, nil
}

func restoreStagedDownloads(files []stagedDownload) error {
	var restoreErr error
	for i := len(files) - 1; i >= 0; i-- {
		stagedInfo, stagedErr := os.Lstat(files[i].staged)
		originalInfo, originalErr := os.Lstat(files[i].original)
		if errors.Is(stagedErr, os.ErrNotExist) && originalErr == nil && originalInfo.Mode().IsRegular() {
			continue
		}
		if stagedErr != nil {
			if restoreErr == nil {
				restoreErr = stagedErr
			}
			continue
		}
		if !stagedInfo.Mode().IsRegular() || stagedInfo.Mode()&os.ModeSymlink != 0 || originalErr == nil {
			if restoreErr == nil {
				restoreErr = fmt.Errorf("download deletion recovery path is unsafe")
			}
			continue
		}
		if !errors.Is(originalErr, os.ErrNotExist) {
			if restoreErr == nil {
				restoreErr = originalErr
			}
			continue
		}
		if err := os.Rename(files[i].staged, files[i].original); err != nil && restoreErr == nil {
			restoreErr = err
		}
	}
	return restoreErr
}

func writeDeletionJournal(root string, files []stagedDownload) error {
	trash, _, err := resolveDownloadPath(root, downloadTrashDirectory)
	if err != nil {
		return err
	}
	journalPath := filepath.Join(trash, downloadDeletionJournal)
	if _, err := os.Lstat(journalPath); err == nil {
		return fmt.Errorf("pending downloaded file deletion must be recovered first")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	journal := deletionJournal{Version: 1, Entries: make([]deletionJournalEntry, 0, len(files))}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	for _, file := range files {
		relative, err := filepath.Rel(absoluteRoot, file.original)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return fmt.Errorf("download deletion target escaped its root")
		}
		journal.Entries = append(journal.Entries, deletionJournalEntry{Original: filepath.ToSlash(relative), Staged: filepath.Base(file.staged)})
	}
	temporary, err := os.CreateTemp(trash, ".journal-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	removeTemporary := true
	defer func() {
		_ = temporary.Close()
		if removeTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()
	encoder := json.NewEncoder(temporary)
	if err := encoder.Encode(journal); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, journalPath); err != nil {
		return err
	}
	removeTemporary = false
	return syncDirectory(trash)
}

func readDeletionJournal(root string) ([]stagedDownload, error) {
	trash, _, err := resolveDownloadPath(root, downloadTrashDirectory)
	if err != nil {
		return nil, err
	}
	trashInfo, err := os.Lstat(trash)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !trashInfo.IsDir() || trashInfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil
	}
	journalPath := filepath.Join(trash, downloadDeletionJournal)
	info, err := os.Lstat(journalPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 1<<20 {
		return nil, fmt.Errorf("download deletion journal is invalid")
	}
	file, err := os.Open(journalPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var journal deletionJournal
	if err := decoder.Decode(&journal); err != nil || journal.Version != 1 || len(journal.Entries) == 0 || len(journal.Entries) > 1000 {
		return nil, fmt.Errorf("download deletion journal is invalid")
	}
	files := make([]stagedDownload, 0, len(journal.Entries))
	for _, entry := range journal.Entries {
		original, relative, err := resolveDownloadPath(root, entry.Original)
		if err != nil || relative == "" || reservedDownloadPath(relative) || entry.Staged != filepath.Base(entry.Staged) || !strings.HasPrefix(entry.Staged, "delete-") {
			return nil, fmt.Errorf("download deletion journal contains an unsafe path")
		}
		files = append(files, stagedDownload{original: original, staged: filepath.Join(trash, entry.Staged)})
	}
	return files, nil
}

func recoverDownloadTrash(ctx context.Context, root string, store *queue.Store) error {
	files, err := readDeletionJournal(root)
	if err != nil || len(files) == 0 {
		return err
	}
	targets := make([]string, 0, len(files))
	for _, file := range files {
		targets = append(targets, file.original)
	}
	unlock := downloadguard.LockMany(targets)
	defer unlock()
	tasks, err := store.List(ctx)
	if err != nil {
		return err
	}
	restore := false
	for _, file := range files {
		completed, active := taskOwnership(tasks, file.original)
		if completed || active {
			restore = true
			break
		}
	}
	if restore {
		if err := restoreStagedDownloads(files); err != nil {
			return fmt.Errorf("restore interrupted downloaded file deletion: %w", err)
		}
	} else {
		for _, file := range files {
			info, err := os.Lstat(file.staged)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("download deletion staging path is unsafe")
			}
			if err := os.Remove(file.staged); err != nil {
				return err
			}
		}
	}
	return finishDeletionJournal(root)
}

// RecoverDownloadDeletions reconciles an interrupted deletion before workers start.
func RecoverDownloadDeletions(ctx context.Context, root string, store *queue.Store) error {
	downloadDeletionMu.Lock()
	defer downloadDeletionMu.Unlock()
	return recoverDownloadTrash(ctx, root, store)
}

func finishDeletionJournal(root string) error {
	trash, _, err := resolveDownloadPath(root, downloadTrashDirectory)
	if err != nil {
		return err
	}
	journalPath := filepath.Join(trash, downloadDeletionJournal)
	if err := os.Remove(journalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncDirectory(trash); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = os.Remove(trash)
	return nil
}

func syncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("not a directory")
		}
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func contentDisposition(disposition, name string) string {
	return mime.FormatMediaType(disposition, map[string]string{"filename": name})
}
