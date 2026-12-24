package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/scheduler"
)

type remoteDeviceContextKey struct{}

type remoteDownload struct {
	ID              string       `json:"id"`
	ChatID          int64        `json:"chat_id,omitempty"`
	MessageID       int64        `json:"message_id,omitempty"`
	FileName        string       `json:"file_name"`
	ExpectedSize    int64        `json:"expected_size"`
	DownloadedBytes int64        `json:"downloaded_bytes"`
	Status          queue.Status `json:"status"`
	SpeedBPS        float64      `json:"speed_bps,omitempty"`
	ETASeconds      int64        `json:"eta_seconds,omitempty"`
	LastError       string       `json:"last_error,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

func registerRemoteRoutes(mux *http.ServeMux, deps Dependencies, conversationSyncs *conversationSyncManager) {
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
			writeError(w, http.StatusConflict, fmt.Errorf("Telegram account must be connected before pairing"))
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
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":      token,
			"device":     device,
			"node_name":  deps.Info.NodeName,
			"version":    deps.Info.Version,
			"platform":   runtime.GOOS,
			"account_id": device.AccountID,
		})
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
				writeError(w, http.StatusConflict, fmt.Errorf("host Telegram account is unavailable or changed"))
				return
			}
			ctx := context.WithValue(r.Context(), remoteDeviceContextKey{}, device)
			next(w, r.WithContext(ctx))
		}
	}

	mux.HandleFunc("GET /api/remote/node", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		accountState := deps.Telegram.Status(device.AccountID)
		overview := map[string]any{}
		if counts, err := deps.Queue.StatusCounts(r.Context()); err == nil {
			overview["counts"] = counts
		}
		var totalSpeed float64
		var settings any
		if t, ok := deps.Scheduler.(downloadTuner); ok {
			for _, speed := range t.Stats().Speeds() {
				totalSpeed += speed
			}
			settings = t.DownloadSettings()
		}
		overview["total_speed_bps"] = math.Round(totalSpeed)
		if root, err := activeDownloadRoot(r.Context(), deps); err == nil {
			if free, size, ok := diskSpace(root); ok {
				overview["disk_free_bytes"] = free
				overview["disk_total_bytes"] = size
			}
		}
		selectedDir, _ := deps.Queue.GetSetting(r.Context(), downloadDirectorySetting)
		writeJSON(w, http.StatusOK, map[string]any{
			"node_name":          deps.Info.NodeName,
			"version":            deps.Info.Version,
			"platform":           runtime.GOOS,
			"fnos":               deps.DownloadRoots != nil,
			"allow_any_root":     deps.AllowAnyDownloadRoot,
			"selected_directory": selectedDir,
			"device":             device,
			"account": map[string]any{
				"account_id":   accountState.AccountID,
				"status":       accountState.Status,
				"display_name": accountState.DisplayName,
				"username":     accountState.Username,
			},
			"overview":          overview,
			"download_settings": settings,
		})
	}))

	mux.HandleFunc("GET /api/remote/chats", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		q := catalog.ChatQuery{
			AccountID: device.AccountID,
			Query:     r.URL.Query().Get("q"),
			Kind:      r.URL.Query().Get("kind"),
		}
		if raw := r.URL.Query().Get("archived"); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			q.Archived = &v
		}
		items, err := deps.Catalog.ListChats(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, items)
	}))

	mux.HandleFunc("POST /api/remote/chats/sync", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		count, err := deps.Telegram.SyncChats(r.Context(), device.AccountID)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"synced": count})
	}))

	mux.HandleFunc("POST /api/remote/chats/{chat}/media/sync", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		if conversationSyncs == nil {
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "idle"})
			return
		}
		clientID, selection, err := conversationSelection(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusAccepted, conversationSyncs.start(device.AccountID, chatID, clientID, selection))
	}))

	mux.HandleFunc("GET /api/remote/chats/{chat}/media/sync", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		if conversationSyncs == nil {
			writeJSON(w, http.StatusOK, map[string]string{"status": "idle"})
			return
		}
		writeJSON(w, http.StatusOK, conversationSyncs.status(device.AccountID, chatID))
	}))

	mux.HandleFunc("GET /api/remote/chats/{chat}/messages", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		q, err := parseMessageQuery(r, device.AccountID, chatID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		items, total, err := deps.Catalog.ListMessages(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "offset": q.Offset, "limit": q.Limit})
	}))

	mux.HandleFunc("GET /api/remote/chats/{chat}/topics", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		items, err := deps.Catalog.ListTopics(r.Context(), device.AccountID, chatID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, items)
	}))

	mux.HandleFunc("GET /api/remote/media", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		q, err := mediaQuery(r, 0)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		q.AccountID = device.AccountID
		items, total, err := deps.Catalog.SearchMedia(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "offset": q.Offset, "limit": q.Limit})
	}))

	mux.HandleFunc("GET /api/remote/chats/{chat}/media", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		q, err := mediaQuery(r, chatID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		q.AccountID = device.AccountID
		items, total, err := deps.Catalog.SearchMedia(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "offset": q.Offset, "limit": q.Limit})
	}))

	mux.HandleFunc("GET /api/remote/search", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 30 {
			limit = 12
		}
		results := []searchResult{}
		if q != "" {
			if chats, err := deps.Catalog.ListChats(r.Context(), catalog.ChatQuery{AccountID: device.AccountID, Query: q}); err == nil {
				for i, c := range chats {
					if i >= limit {
						break
					}
					sub := chatKindLabel(c.Kind)
					if c.Username != "" {
						sub += " · @" + c.Username
					}
					results = append(results, searchResult{Kind: "chat", Title: c.Title, Sub: sub, AccountID: device.AccountID, ChatID: c.ID, ChatKind: c.Kind})
				}
			}
			if hits, err := deps.Catalog.SearchMediaGlobal(r.Context(), device.AccountID, q, limit); err == nil {
				for _, h := range hits {
					results = append(results, searchResult{Kind: "media", Title: h.FileName, Sub: h.ChatTitle, AccountID: h.AccountID, ChatID: h.ChatID, MessageID: h.MessageID, MediaType: h.MediaType, Size: h.Size})
				}
			}
			lower := strings.ToLower(q)
			if tasks, err := deps.Queue.List(r.Context()); err == nil {
				n := 0
				for _, t := range tasks {
					if t.AccountID != device.AccountID {
						continue
					}
					if n >= limit {
						break
					}
					if strings.Contains(strings.ToLower(t.FileName), lower) {
						results = append(results, searchResult{Kind: "download", Title: t.FileName, Sub: string(t.Status), AccountID: t.AccountID, ChatID: t.ChatID, MessageID: t.MessageID})
						n++
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"query": q, "results": results})
	}))

	mux.HandleFunc("GET /api/remote/chats/{chat}/messages/{message}/thumbnail", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		messageID, ok := pathInt64(w, r, "message")
		if !ok {
			return
		}
		opener, ok := deps.Telegram.(MediaOpener)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("media preview is unavailable"))
			return
		}
		content, name, contentType, err := opener.OpenMedia(r.Context(), device.AccountID, chatID, messageID, true)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		if closer, canClose := content.(interface{ Close() error }); canClose {
			defer closer.Close()
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.Header().Set("Cache-Control", "private, max-age=300")
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		http.ServeContent(w, r, name, time.Time{}, content)
	}))

	mux.HandleFunc("GET /api/remote/download-directories", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		writeRemoteDownloadDirectories(w, r, deps)
	}))
	mux.HandleFunc("GET /api/remote/download-directories/children", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		writeRemoteDownloadDirectoryChildren(w, r, deps)
	}))
	mux.HandleFunc("POST /api/remote/download-directories", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		createRemoteDownloadDirectory(w, r, deps)
	}))
	mux.HandleFunc("PUT /api/remote/download-directories/selection", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		updateRemoteSelectedDownloadDirectory(w, r, deps)
	}))

	mux.HandleFunc("GET /api/remote/settings/download", remoteHandler(func(w http.ResponseWriter, _ *http.Request) {
		t, ok := deps.Scheduler.(downloadTuner)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("runtime download settings unavailable"))
			return
		}
		writeJSON(w, http.StatusOK, t.DownloadSettings())
	}))
	mux.HandleFunc("PUT /api/remote/settings/download", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		t, ok := deps.Scheduler.(downloadTuner)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("runtime download settings unavailable"))
			return
		}
		var body scheduler.Settings
		if !decodeJSON(w, r, &body) {
			return
		}
		applied, err := t.ApplyDownloadSettings(body)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		for key, value := range map[string]int64{settingMaxConcurrent: int64(applied.MaxConcurrent), settingParallel: int64(applied.Parallel), settingSpeedLimit: applied.GlobalSpeedLimit} {
			if err := deps.Queue.SetSetting(r.Context(), key, strconv.FormatInt(value, 10)); err != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("settings applied but not saved"))
				return
			}
		}
		writeJSON(w, http.StatusOK, applied)
	}))

	mux.HandleFunc("GET /api/remote/downloads", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		tasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		var speeds map[string]float64
		if t, ok := deps.Scheduler.(downloadTuner); ok {
			speeds = t.Stats().Speeds()
		}
		filtered := make([]remoteDownload, 0, len(tasks))
		for _, task := range tasks {
			if task.AccountID == device.AccountID {
				item := remoteDownload{
					ID:              task.ID,
					ChatID:          task.ChatID,
					MessageID:       task.MessageID,
					FileName:        task.FileName,
					ExpectedSize:    task.ExpectedSize,
					DownloadedBytes: task.DownloadedBytes,
					Status:          task.Status,
					LastError:       task.LastError,
					CreatedAt:       task.CreatedAt,
					UpdatedAt:       task.UpdatedAt,
				}
				if speed := speeds[task.ID]; speed > 0 && task.Status == queue.StatusRunning {
					item.SpeedBPS = math.Round(speed)
					if left := task.ExpectedSize - task.DownloadedBytes; left > 0 {
						item.ETASeconds = int64(math.Ceil(float64(left) / speed))
					}
				}
				filtered = append(filtered, item)
			}
		}
		writeJSON(w, http.StatusOK, filtered)
	}))

	mux.HandleFunc("POST /api/remote/downloads/actions", remoteHandler(func(w http.ResponseWriter, r *http.Request) {
		device := r.Context().Value(remoteDeviceContextKey{}).(remote.Device)
		var body struct {
			IDs         []string `json:"ids"`
			Action      string   `json:"action"`
			DeleteFiles *bool    `json:"delete_files,omitempty"`
		}
		if !decodeJSONLimit(w, r, &body, 32<<10) {
			return
		}
		if len(body.IDs) == 0 || len(body.IDs) > 200 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("ids must contain between 1 and 200 tasks"))
			return
		}
		seen := make(map[string]struct{}, len(body.IDs))
		tasks := make([]queue.Task, 0, len(body.IDs))
		cleanIDs := make([]string, 0, len(body.IDs))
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
			cleanIDs = append(cleanIDs, id)
		}
		if body.Action == "prioritize" {
			updated, err := deps.Queue.Prioritize(r.Context(), cleanIDs)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			deps.Scheduler.Notify()
			writeJSON(w, http.StatusOK, map[string]int{"updated": int(updated)})
			return
		}
		if err := validateRemoteDownloadAction(body.Action, tasks); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		if body.Action == "delete" {
			deleteFiles := body.DeleteFiles == nil || *body.DeleteFiles
			if err := deleteDownloadsWithOptions(r.Context(), deps, device.AccountID, tasks, deleteFiles); err != nil {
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
			Directory   *string `json:"directory,omitempty"`
			FileName    string  `json:"file_name,omitempty"`
			Flat        bool    `json:"flat,omitempty"`
			StartPaused bool    `json:"start_paused,omitempty"`
			Prioritize  bool    `json:"prioritize,omitempty"`
			Items       []struct {
				ChatID         int64  `json:"chat_id"`
				MessageID      int64  `json:"message_id"`
				FileName       string `json:"file_name,omitempty"`
				ExpectedSize   int64  `json:"expected_size,omitempty"`
				IdempotencyKey string `json:"idempotency_key"`
			} `json:"items"`
		}
		if !decodeJSONLimit(w, r, &body, 128<<10) {
			return
		}
		if len(body.Items) == 0 || len(body.Items) > 500 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("items must contain between 1 and 500 messages"))
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		root, err := activeDownloadRoot(r.Context(), deps)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		var directory string
		if body.Directory != nil {
			targetDir, rel, resolveErr := resolveDownloadPath(root, *body.Directory)
			if resolveErr != nil || reservedDownloadPath(rel) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid download directory"))
				return
			}
			info, statErr := os.Stat(targetDir)
			if statErr != nil || !info.IsDir() {
				writeError(w, http.StatusNotFound, fmt.Errorf("download directory not found"))
				return
			}
			directory = targetDir
		} else {
			directory, err = selectedDownloadDirectory(r.Context(), deps)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}

		maxPriority := 0
		if body.Prioritize {
			if existingList, listErr := deps.Queue.List(r.Context()); listErr == nil {
				for _, t := range existingList {
					if t.Priority > maxPriority {
						maxPriority = t.Priority
					}
				}
			}
		}
		initialStatus := queue.StatusQueued
		if body.StartPaused {
			initialStatus = queue.StatusPaused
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
				writeError(w, http.StatusBadGateway, fmt.Errorf("host returned an invalid media identity"))
				return
			}
			nameCandidate := media.FileName
			if len(body.Items) == 1 && strings.TrimSpace(body.FileName) != "" {
				nameCandidate = body.FileName
			}
			filename := safeFileName(nameCandidate, media.MessageID)
			var target string
			if body.Flat {
				target = filepath.Join(directory, filename)
			} else {
				target = filepath.Join(directory, device.AccountID, strconv.FormatInt(media.ChatID, 10), filename)
			}
			if _, relTarget, checkErr := resolveDownloadPath(root, filepath.ToSlash(mustRelativePath(root, target))); checkErr != nil || relTarget == "" || reservedDownloadPath(relTarget) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid target download path"))
				return
			}
			task := queue.Task{
				ID:           fmt.Sprintf("%s-%d-%d", device.AccountID, media.ChatID, media.MessageID),
				AccountID:    device.AccountID,
				ChatID:       media.ChatID,
				MessageID:    media.MessageID,
				FileName:     filename,
				TargetPath:   target,
				TempPath:     target + ".part",
				ExpectedSize: media.Size,
				Status:       initialStatus,
			}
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
		if body.Prioritize && len(tasks) > 0 {
			for i := range tasks {
				tasks[i].Priority = maxPriority + len(tasks) - i
			}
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
		if !body.StartPaused && created > 0 {
			deps.Scheduler.Notify()
		}
		writeJSON(w, http.StatusCreated, map[string]int{"created": created, "existing": len(body.Items) - created})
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
	if r.URL.Query().Get("mode") == "roots" || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Directory-Mode")), "roots") {
		writeJSON(w, http.StatusOK, map[string]any{"selected": selected, "directories": []string{}})
		return
	}
	directories, err := listDownloadDirectories(root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected": selected, "directories": directories})
}

func writeRemoteDownloadDirectoryChildren(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	root, err := activeDownloadRoot(r.Context(), deps)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	target, relative, err := resolveDownloadPath(root, r.URL.Query().Get("path"))
	if err != nil || reservedDownloadPath(relative) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid download directory"))
		return
	}
	if relative == "" {
		_ = os.MkdirAll(target, 0o750)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"path":               relative,
		"writable":           canWriteTraverseDir(target),
		"items":              entries,
		"skipped_unreadable": skipped,
	})
}

func createRemoteDownloadDirectory(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	var body struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	root, err := activeDownloadRoot(r.Context(), deps)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	target, relative, err := resolveDownloadPath(root, body.Path)
	if err != nil || relative == "" || reservedDownloadPath(relative) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid download directory"))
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
		writeError(w, http.StatusForbidden, fmt.Errorf("remote devices cannot change the host download root"))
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
