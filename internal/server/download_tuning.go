package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/scheduler"
)

const (
	// DownloadChunkSize is one upload.getFile request (512 KiB balances
	// throughput, fast progress/speed updates and low head-of-line latency).
	DownloadChunkSize = 512 << 10
	// DefaultParallelChunks keeps four chunk requests in flight per file.
	DefaultParallelChunks = 4
	// MaxDownloadWorkers bounds how far concurrency can be raised at runtime.
	MaxDownloadWorkers = 8

	settingMaxConcurrent = "download.max_concurrent"
	settingParallel      = "download.parallel_chunks"
	settingSpeedLimit    = "download.speed_limit"
)

// downloadTuner is implemented by the scheduler; optional so tests and older
// wiring keep working without runtime tuning.
type downloadTuner interface {
	DownloadSettings() scheduler.Settings
	ApplyDownloadSettings(scheduler.Settings) (scheduler.Settings, error)
	Stats() *downloader.Stats
}

// LoadDownloadSettings returns persisted runtime settings, falling back to
// defaults for missing or invalid values.
func LoadDownloadSettings(ctx context.Context, store *queue.Store, defaults scheduler.Settings) scheduler.Settings {
	out := defaults
	read := func(key string, min, max int64) (int64, bool) {
		raw, err := store.GetSetting(ctx, key)
		if err != nil || raw == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < min || n > max {
			return 0, false
		}
		return n, true
	}
	if n, ok := read(settingMaxConcurrent, 1, MaxDownloadWorkers); ok {
		out.MaxConcurrent = int(n)
	}
	if n, ok := read(settingParallel, 1, 16); ok {
		out.Parallel = int(n)
	}
	if n, ok := read(settingSpeedLimit, 0, math.MaxInt64); ok {
		out.GlobalSpeedLimit = n
	}
	if out.MaxConcurrent < 1 || out.MaxConcurrent > MaxDownloadWorkers {
		out.MaxConcurrent = 2
	}
	if out.Parallel < 1 || out.Parallel > 16 {
		out.Parallel = DefaultParallelChunks
	}
	if out.GlobalSpeedLimit < 0 {
		out.GlobalSpeedLimit = 0
	}
	return out
}

type downloadItem struct {
	queue.Task
	SpeedBPS   float64 `json:"speed_bps,omitempty"`
	ETASeconds int64   `json:"eta_seconds,omitempty"`
}

func withSpeeds(tasks []queue.Task, speeds map[string]float64) []downloadItem {
	items := make([]downloadItem, len(tasks))
	for i, task := range tasks {
		items[i] = downloadItem{Task: task}
		if speed := speeds[task.ID]; speed > 0 && task.Status == queue.StatusRunning {
			items[i].SpeedBPS = math.Round(speed)
			if left := task.ExpectedSize - task.DownloadedBytes; left > 0 {
				items[i].ETASeconds = int64(math.Ceil(float64(left) / speed))
			}
		}
	}
	return items
}

func registerDownloadTuningRoutes(mux *http.ServeMux, deps Dependencies) {
	tuner := func(w http.ResponseWriter) (downloadTuner, bool) {
		t, ok := deps.Scheduler.(downloadTuner)
		if !ok {
			writeError(w, http.StatusNotImplemented, fmt.Errorf("runtime download settings unavailable"))
		}
		return t, ok
	}
	mux.HandleFunc("GET /api/settings/download", func(w http.ResponseWriter, r *http.Request) {
		t, ok := tuner(w)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, t.DownloadSettings())
	})
	mux.HandleFunc("PUT /api/settings/download", func(w http.ResponseWriter, r *http.Request) {
		t, ok := tuner(w)
		if !ok {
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
	})
	mux.HandleFunc("GET /api/downloads/overview", func(w http.ResponseWriter, r *http.Request) {
		counts, err := deps.Queue.StatusCounts(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		var total float64
		if t, ok := deps.Scheduler.(downloadTuner); ok {
			for _, speed := range t.Stats().Speeds() {
				total += speed
			}
		}
		overview := map[string]any{"counts": counts, "total_speed_bps": math.Round(total)}
		if root, err := activeDownloadRoot(r.Context(), deps); err == nil {
			if free, size, ok := diskSpace(root); ok {
				overview["disk_free_bytes"] = free
				overview["disk_total_bytes"] = size
			}
		}
		writeJSON(w, http.StatusOK, overview)
	})
	mux.HandleFunc("GET /api/accounts/{account}/media/selection/summary", func(w http.ResponseWriter, r *http.Request) {
		accountID := r.PathValue("account")
		chatIDs, err := parseChatIDsParam(r.URL.Query().Get("chats"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if r.URL.Query().Get("preview") == "1" {
			items, listErr := deps.Catalog.ListSelectedChats(r.Context(), accountID, chatIDs)
			if listErr != nil {
				writeError(w, http.StatusInternalServerError, listErr)
				return
			}
			var totalBytes int64
			type previewItem struct {
				ChatID    int64  `json:"chat_id"`
				ChatTitle string `json:"chat_title,omitempty"`
				MessageID int64  `json:"message_id"`
				FileName  string `json:"file_name"`
				Size      int64  `json:"size"`
				MediaType string `json:"media_type"`
			}
			limit := 50
			if len(items) < limit {
				limit = len(items)
			}
			preview := make([]previewItem, 0, limit)
			for i, m := range items {
				totalBytes += m.Size
				if i < limit {
					preview = append(preview, previewItem{
						ChatID:    m.ChatID,
						ChatTitle: m.ChatTitle,
						MessageID: m.MessageID,
						FileName:  safeFileName(m.FileName, m.MessageID),
						Size:      m.Size,
						MediaType: m.MediaType,
					})
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "bytes": totalBytes, "items": preview})
			return
		}
		count, bytes, err := deps.Catalog.SelectedSummaryChats(r.Context(), accountID, chatIDs)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"count": count, "bytes": bytes})
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/selection/summary", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		accountID := r.PathValue("account")
		if r.URL.Query().Get("preview") == "1" {
			items, err := deps.Catalog.ListSelected(r.Context(), accountID, chatID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			var totalBytes int64
			type previewItem struct {
				MessageID int64  `json:"message_id"`
				FileName  string `json:"file_name"`
				Size      int64  `json:"size"`
				MediaType string `json:"media_type"`
			}
			limit := 50
			if len(items) < limit {
				limit = len(items)
			}
			preview := make([]previewItem, 0, limit)
			for i, m := range items {
				totalBytes += m.Size
				if i < limit {
					preview = append(preview, previewItem{
						MessageID: m.MessageID,
						FileName:  safeFileName(m.FileName, m.MessageID),
						Size:      m.Size,
						MediaType: m.MediaType,
					})
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "bytes": totalBytes, "items": preview})
			return
		}
		count, bytes, err := deps.Catalog.SelectedSummary(r.Context(), accountID, chatID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"count": count, "bytes": bytes})
	})
	mux.HandleFunc("GET /api/downloads/{task}/content", func(w http.ResponseWriter, r *http.Request) {
		taskID := strings.TrimSpace(r.PathValue("task"))
		if taskID == "" || len(taskID) > 256 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid task id"))
			return
		}
		task, err := deps.Queue.Get(r.Context(), taskID)
		if err != nil {
			writeError(w, http.StatusNotFound, fmt.Errorf("download task not found"))
			return
		}
		if task.Status != queue.StatusCompleted || strings.HasSuffix(strings.ToLower(task.TargetPath), ".part") {
			writeError(w, http.StatusNotFound, fmt.Errorf("completed downloaded file not found"))
			return
		}
		roots, err := allowedDownloadRoots(r.Context(), deps)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		var resolved string
		for _, root := range roots {
			candidate, rel, resolveErr := resolveDownloadPath(root, filepath.ToSlash(mustRelativePath(root, task.TargetPath)))
			if resolveErr == nil && rel != "" && candidate == task.TargetPath {
				resolved = candidate
				break
			}
		}
		if resolved == "" {
			writeError(w, http.StatusForbidden, fmt.Errorf("downloaded file is outside authorized roots"))
			return
		}
		info, err := os.Lstat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			writeError(w, http.StatusNotFound, fmt.Errorf("本地文件不存在，可能已被移动或删除"))
			return
		}
		disposition := "inline"
		if r.URL.Query().Get("download") == "1" {
			disposition = "attachment"
		}
		w.Header().Set("Content-Disposition", contentDisposition(disposition, filepath.Base(resolved)))
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		http.ServeFile(w, r, resolved)
	})
}
