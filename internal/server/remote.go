package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
)

type remoteDeviceContextKey struct{}

type remoteDownload struct {
	ID              string       `json:"id"`
	FileName        string       `json:"file_name"`
	ExpectedSize    int64        `json:"expected_size"`
	DownloadedBytes int64        `json:"downloaded_bytes"`
	Status          queue.Status `json:"status"`
	LastError       string       `json:"last_error,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

func registerRemoteRoutes(mux *http.ServeMux, deps Dependencies) {
	if deps.Remote == nil {
		return
	}
	mux.HandleFunc("POST /api/device-pairings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AccountID string `json:"account_id"`
		}
		if !decodeJSONLimit(w, r, &body, 1024) {
			return
		}
		state := deps.Telegram.Status(body.AccountID)
		if state.Status != "authorized" || state.UserID <= 0 {
			writeError(w, http.StatusConflict, fmt.Errorf("NAS Telegram account must be connected before pairing"))
			return
		}
		nodeName := strings.TrimSpace(deps.Info.NodeName)
		if nodeName == "" {
			nodeName = "Teldeck"
		}
		pairing, err := deps.Remote.CreatePairing(r.Context(), body.AccountID, state.UserID, nodeName, 5*time.Minute)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, pairing)
	})
	mux.HandleFunc("POST /api/device-pairings/claim", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code   string `json:"code"`
			Name   string `json:"name"`
			UserID int64  `json:"telegram_user_id"`
		}
		if !decodeJSONLimit(w, r, &body, 2048) {
			return
		}
		token, device, err := deps.Remote.Claim(r.Context(), body.Code, body.Name, body.UserID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, map[string]any{"token": token, "device": device, "node_name": deps.Info.NodeName})
	})
	mux.HandleFunc("GET /api/devices", func(w http.ResponseWriter, r *http.Request) {
		devices, err := deps.Remote.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, devices)
	})
	mux.HandleFunc("DELETE /api/devices/{device}", func(w http.ResponseWriter, r *http.Request) {
		if err := deps.Remote.Revoke(r.Context(), r.PathValue("device")); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	remoteHandler := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			authorization := strings.TrimSpace(r.Header.Get("Authorization"))
			if !strings.HasPrefix(authorization, "Bearer ") {
				writeError(w, http.StatusUnauthorized, remote.ErrUnauthorized)
				return
			}
			device, err := deps.Remote.Authenticate(r.Context(), strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer ")))
			if err != nil {
				writeError(w, http.StatusUnauthorized, remote.ErrUnauthorized)
				return
			}
			state := deps.Telegram.Status(device.AccountID)
			if state.Status != "authorized" || state.UserID != device.UserID {
				writeError(w, http.StatusConflict, fmt.Errorf("NAS Telegram account is unavailable or changed"))
				return
			}
			ctx := context.WithValue(r.Context(), remoteDeviceContextKey{}, device)
			next(w, r.WithContext(ctx))
		}
	}
	mux.HandleFunc("GET /api/remote/node", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		writeJSON(w, http.StatusOK, map[string]any{"node_name": deps.Info.NodeName, "device": device})
	}))
	mux.HandleFunc("GET /api/remote/download-directories", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		writeRemoteDownloadDirectories(w, r, deps)
	}))
	mux.HandleFunc("PUT /api/remote/download-directories/selection", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		updateRemoteSelectedDownloadDirectory(w, r, deps)
	}))
	mux.HandleFunc("GET /api/remote/downloads", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		filtered := make([]remoteDownload, 0, len(tasks))
		for _, task := range tasks {
			if task.AccountID == device.AccountID {
				filtered = append(filtered, remoteDownload{ID: task.ID, FileName: task.FileName, ExpectedSize: task.ExpectedSize, DownloadedBytes: task.DownloadedBytes, Status: task.Status, LastError: task.LastError, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt})
			}
		}
		writeJSON(w, http.StatusOK, filtered)
	}))
	mux.HandleFunc("POST /api/remote/downloads/actions", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		var body struct {
			IDs    []string `json:"ids"`
			Action string   `json:"action"`
		}
		if !decodeJSONLimit(w, r, &body, 16<<10) {
			return
		}
		if len(body.IDs) == 0 || len(body.IDs) > 100 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("ids must contain between 1 and 100 tasks"))
			return
		}
		seen := make(map[string]struct{}, len(body.IDs))
		tasks := make([]queue.Task, 0, len(body.IDs))
		for _, id := range body.IDs {
			id = strings.TrimSpace(id)
			if id == "" || len(id) > 256 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid task id"))
				return
			}
			if _, duplicate := seen[id]; duplicate {
				continue
			}
			seen[id] = struct{}{}
			task, err := deps.Queue.Get(r.Context(), id)
			if err != nil || task.AccountID != device.AccountID {
				writeError(w, http.StatusNotFound, fmt.Errorf("download task not found"))
				return
			}
			tasks = append(tasks, task)
		}
		if err := validateRemoteDownloadAction(body.Action, tasks); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		if body.Action == "delete" {
			if err := deleteRemoteDownloads(r.Context(), deps, device.AccountID, tasks); err != nil {
				writeError(w, http.StatusConflict, err)
				return
			}
		} else {
			for _, task := range tasks {
				if err := applyRemoteDownloadAction(r.Context(), deps.Scheduler, body.Action, task); err != nil {
					writeError(w, http.StatusConflict, err)
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]int{"updated": len(tasks)})
	}))
	mux.HandleFunc("POST /api/remote/downloads", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		var body struct {
			Items []struct {
				ChatID         int64  `json:"chat_id"`
				MessageID      int64  `json:"message_id"`
				FileName       string `json:"file_name,omitempty"`
				ExpectedSize   int64  `json:"expected_size,omitempty"`
				IdempotencyKey string `json:"idempotency_key"`
			} `json:"items"`
		}
		if !decodeJSONLimit(w, r, &body, 64<<10) {
			return
		}
		if len(body.Items) == 0 || len(body.Items) > 100 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("items must contain between 1 and 100 messages"))
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		directory, err := selectedDownloadDirectory(r.Context(), deps)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		tasks := make([]queue.Task, 0, len(body.Items))
		seenTasks := make(map[string]struct{}, len(body.Items))
		seenTargets := make(map[string]struct{}, len(body.Items))
		for _, item := range body.Items {
			if item.ChatID == 0 || item.MessageID <= 0 || strings.TrimSpace(item.IdempotencyKey) == "" || len(item.IdempotencyKey) > 128 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid media reference"))
				return
			}
			media, err := deps.Telegram.ResolveRemoteMedia(r.Context(), device.AccountID, item.ChatID, item.MessageID)
			if err != nil {
				status := http.StatusConflict
				if !errors.Is(err, remote.ErrProtectedContent) {
					status = http.StatusBadGateway
				}
				writeError(w, status, err)
				return
			}
			sourceChatID := item.ChatID
			if sourceChatID < 0 {
				sourceChatID = -sourceChatID
			}
			if media.ChatID <= 0 || media.ChatID != sourceChatID || media.MessageID != item.MessageID || media.AccountID != device.AccountID {
				writeError(w, http.StatusBadGateway, fmt.Errorf("NAS returned an invalid media identity"))
				return
			}
			filename := safeFileName(media.FileName, media.MessageID)
			target := filepath.Join(directory, device.AccountID, strconv.FormatInt(media.ChatID, 10), filename)
			task := queue.Task{ID: fmt.Sprintf("%s-%d-%d", device.AccountID, media.ChatID, media.MessageID), AccountID: device.AccountID, ChatID: media.ChatID, MessageID: media.MessageID, FileName: filename, TargetPath: target, TempPath: target + ".part", ExpectedSize: media.Size, Status: queue.StatusQueued}
			if _, duplicate := seenTasks[task.ID]; duplicate {
				continue
			}
			if _, collision := seenTargets[target]; collision {
				writeError(w, http.StatusConflict, fmt.Errorf("multiple selected messages resolve to the same target file"))
				return
			}
			seenTasks[task.ID] = struct{}{}
			seenTargets[target] = struct{}{}
			if exists, err := downloadAlreadyQueued(r.Context(), deps.Queue, task); err != nil {
				writeError(w, http.StatusConflict, err)
				return
			} else if exists {
				continue
			}
			tasks = append(tasks, task)
		}
		targets := make([]string, 0, len(tasks))
		for _, task := range tasks {
			targets = append(targets, task.TargetPath)
		}
		unlockTargets, available := downloadguard.TryLockMany(targets)
		if !available {
			writeError(w, http.StatusConflict, fmt.Errorf("target file is busy; retry after its active download finishes"))
			return
		}
		created, err := deps.Queue.AddBatch(r.Context(), tasks)
		unlockTargets()
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		deps.Scheduler.Notify()
		writeJSON(w, http.StatusCreated, map[string]int{"created": created})
	}))
}

func writeRemoteDownloadDirectories(w http.ResponseWriter, r *http.Request, deps Dependencies) {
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
	directories, err := listDownloadDirectories(root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected": selected, "directories": directories})
}

func updateRemoteSelectedDownloadDirectory(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	var body struct {
		Path string `json:"path"`
		Root string `json:"root"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Root) != "" {
		writeError(w, http.StatusForbidden, fmt.Errorf("remote devices cannot change the fnOS download root"))
		return
	}
	downloadDeletionMu.Lock()
	defer downloadDeletionMu.Unlock()
	root, err := activeDownloadRoot(r.Context(), deps)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	target, relative, err := resolveDownloadPath(root, body.Path)
	if err != nil || reservedDownloadPath(relative) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid download directory"))
		return
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusNotFound, fmt.Errorf("download directory not found"))
		return
	}
	if err := deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, relative); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateRemoteDownloadAction(action string, tasks []queue.Task) error {
	for _, task := range tasks {
		switch action {
		case "start":
			if task.Status == queue.StatusCompleted {
				return fmt.Errorf("completed task %q cannot be started", task.ID)
			}
		case "pause":
			if task.Status != queue.StatusQueued && task.Status != queue.StatusRunning && task.Status != queue.StatusRetryWait && task.Status != queue.StatusNetworkWait && task.Status != queue.StatusPaused {
				return fmt.Errorf("task %q cannot be paused from %s", task.ID, task.Status)
			}
		case "stop":
			if task.Status == queue.StatusCompleted {
				return fmt.Errorf("completed task %q cannot be stopped", task.ID)
			}
		case "delete":
			if task.Status == queue.StatusRunning || task.Status == queue.StatusRetryWait || task.Status == queue.StatusNetworkWait {
				return fmt.Errorf("task %q must be paused or stopped before deletion", task.ID)
			}
		default:
			return fmt.Errorf("unsupported remote download action")
		}
	}
	return nil
}

func applyRemoteDownloadAction(ctx context.Context, scheduler Scheduler, action string, task queue.Task) error {
	switch action {
	case "start":
		if task.Status == queue.StatusQueued || task.Status == queue.StatusRunning || task.Status == queue.StatusNetworkWait {
			return nil
		}
		if task.Status == queue.StatusCanceled || task.Status == queue.StatusBlockedSourceChanged {
			return scheduler.Retry(ctx, task.ID)
		}
		return scheduler.Resume(ctx, task.ID)
	case "pause":
		if task.Status == queue.StatusPaused {
			return nil
		}
		return scheduler.Pause(ctx, task.ID)
	case "stop":
		if task.Status == queue.StatusCanceled {
			return nil
		}
		return scheduler.Cancel(ctx, task.ID)
	default:
		return fmt.Errorf("unsupported remote download action")
	}
}

func deleteRemoteDownloads(ctx context.Context, deps Dependencies, accountID string, tasks []queue.Task) error {
	return deleteDownloadsWithOptions(ctx, deps, accountID, tasks, true)
}

func deleteDownloadsWithOptions(ctx context.Context, deps Dependencies, accountID string, tasks []queue.Task, deleteFiles bool) error {
	roots, rootsErr := allowedDownloadRoots(ctx, deps)
	if rootsErr != nil {
		return rootsErr
	}
	activeRoot, rootErr := activeDownloadRoot(ctx, deps)
	if rootErr != nil {
		return rootErr
	}
	targets := make([]string, 0, len(tasks))
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		targets = append(targets, task.TargetPath)
		ids = append(ids, task.ID)
	}
	downloadDeletionMu.Lock()
	defer downloadDeletionMu.Unlock()
	unlockTargets := downloadguard.LockMany(targets)
	defer unlockTargets()
	if !deleteFiles {
		for _, task := range tasks {
			current, err := deps.Queue.Get(ctx, task.ID)
			if err != nil || (accountID != "" && current.AccountID != accountID) || current.Status == queue.StatusRunning || current.Status == queue.StatusRetryWait || current.Status == queue.StatusNetworkWait {
				return fmt.Errorf("download task %q changed before deletion", task.ID)
			}
		}
		if accountID == "" {
			return deps.Queue.DeleteInactive(ctx, ids)
		}
		return deps.Queue.DeleteInactiveForAccount(ctx, accountID, ids)
	}
	selectedIDs := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		selectedIDs[task.ID] = struct{}{}
	}
	allTasks, listErr := deps.Queue.List(ctx)
	if listErr != nil {
		return listErr
	}
	ownedByUnselected := make(map[string]struct{})
	for _, task := range allTasks {
		if _, selected := selectedIDs[task.ID]; selected {
			continue
		}
		ownedByUnselected[task.TargetPath] = struct{}{}
		ownedByUnselected[task.TempPath] = struct{}{}
	}
	filesByRoot := make(map[string][]string)
	seenFiles := make(map[string]struct{}, len(tasks)*2)
	checkRoots := roots
	if accountID != "" {
		// Remote devices remain scoped strictly to the active download root.
		checkRoots = []string{activeRoot}
	}
	for _, task := range tasks {
		current, err := deps.Queue.Get(ctx, task.ID)
		if err != nil || (accountID != "" && current.AccountID != accountID) || current.Status == queue.StatusRunning || current.Status == queue.StatusRetryWait || current.Status == queue.StatusNetworkWait {
			return fmt.Errorf("download task %q changed before deletion", task.ID)
		}
		for _, candidate := range []string{current.TargetPath, current.TempPath} {
			var matchedRoot, resolved string
			for _, candidateRoot := range checkRoots {
				r, rel, err := resolveDownloadPath(candidateRoot, filepath.ToSlash(mustRelativePath(candidateRoot, candidate)))
				if err == nil && rel != "" && r == candidate {
					matchedRoot = candidateRoot
					resolved = r
					break
				}
			}
			if resolved == "" {
				return fmt.Errorf("download task %q has an unsafe path", task.ID)
			}
			if _, shared := ownedByUnselected[resolved]; shared {
				continue
			}
			info, err := os.Lstat(resolved)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("download task %q file is unsafe", task.ID)
			}
			if _, exists := seenFiles[resolved]; exists {
				continue
			}
			seenFiles[resolved] = struct{}{}
			filesByRoot[matchedRoot] = append(filesByRoot[matchedRoot], resolved)
		}
	}
	type stagedGroup struct {
		root   string
		staged []stagedDownload
	}
	var groups []stagedGroup
	for rootKey, files := range filesByRoot {
		if err := recoverDownloadTrash(ctx, rootKey, deps.Queue); err != nil {
			return err
		}
		staged, err := stageDownloadFiles(rootKey, files)
		if err != nil {
			for _, g := range groups {
				_ = restoreStagedDownloads(g.staged)
				_ = finishDeletionJournal(g.root)
			}
			return err
		}
		groups = append(groups, stagedGroup{root: rootKey, staged: staged})
	}
	var deleteErr error
	if accountID == "" {
		deleteErr = deps.Queue.DeleteInactive(ctx, ids)
	} else {
		deleteErr = deps.Queue.DeleteInactiveForAccount(ctx, accountID, ids)
	}
	if deleteErr != nil {
		for _, g := range groups {
			if restoreErr := restoreStagedDownloads(g.staged); restoreErr != nil {
				return fmt.Errorf("metadata deletion failed and staged files could not be restored; recovery journal retained: %v; restore: %w", deleteErr, restoreErr)
			}
			if finishErr := finishDeletionJournal(g.root); finishErr != nil {
				return fmt.Errorf("metadata deletion failed; files were restored but recovery journal cleanup failed: %v; cleanup: %w", deleteErr, finishErr)
			}
		}
		return deleteErr
	}
	for _, g := range groups {
		for _, file := range g.staged {
			if err := os.Remove(file.staged); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := finishDeletionJournal(g.root); err != nil {
			return err
		}
	}
	return nil
}

func mustRelativePath(root, target string) string {
	root, rootErr := filepath.Abs(root)
	target, targetErr := filepath.Abs(target)
	if rootErr != nil || targetErr != nil {
		return "../invalid"
	}
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return "../invalid"
	}
	return relative
}
