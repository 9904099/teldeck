package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/tgclient"
	qrcode "github.com/skip2/go-qrcode"
)

type Telegram interface {
	Accounts() ([]account.Public, error)
	SaveAccount(account.Credentials) error
	UpdateProxy(id, proxyURL string) (account.Public, error)
	Start(context.Context, string) (tgclient.State, error)
	Status(string) tgclient.State
	StartQR(context.Context, string) (tgclient.State, error)
	StartPhone(context.Context, string, string) (tgclient.State, error)
	SubmitCode(context.Context, string, string) (tgclient.State, error)
	SubmitPassword(context.Context, string, string) (tgclient.State, error)
	Logout(context.Context, string) error
	SyncChats(context.Context, string) (int, error)
	SyncMedia(context.Context, string, int64) (int, error)
	ResolveRemoteMedia(context.Context, string, int64, int64) (catalog.Media, error)
}

type proxyManager interface {
	Proxies(string) ([]tgclient.ProxyView, error)
	AddProxy(string, string, string) (tgclient.ProxyView, error)
	ConnectProxy(context.Context, string, string) (tgclient.ProxyView, error)
}

type Scheduler interface {
	Pause(context.Context, string) error
	Resume(context.Context, string) error
	Cancel(context.Context, string) error
	Retry(context.Context, string) error
	Notify()
}

type MediaOpener interface {
	OpenMedia(context.Context, string, int64, int64, bool) (io.ReadSeeker, string, string, error)
}

type DownloadRootProvider interface {
	SharedAccessibleFolders(context.Context) ([]string, error)
}

type Dependencies struct {
	Context              context.Context
	Queue                *queue.Store
	Catalog              *catalog.Store
	Remote               *remote.Store
	Telegram             Telegram
	Scheduler            Scheduler
	DownloadDir          string
	DownloadRoots        DownloadRootProvider
	AllowAnyDownloadRoot bool
	Info                 Info
	Auth                 *Authenticator
	FrameAncestor        string
}

type App struct {
	handler           http.Handler
	conversationSyncs *conversationSyncManager
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.handler.ServeHTTP(w, r)
}

func (a *App) Shutdown(ctx context.Context) error {
	return a.conversationSyncs.shutdown(ctx)
}

// searchResult 是顶栏全局搜索的统一结果条目。kind 决定前端如何跳转：
// chat → 打开会话；media → 跳媒体检索并按文件名过滤；download → 跳下载队列。
type searchResult struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Sub       string `json:"sub,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	ChatID    int64  `json:"chat_id,omitempty"`
	ChatKind  string `json:"chat_kind,omitempty"`
	MessageID int64  `json:"message_id,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

func chatKindLabel(kind string) string {
	switch kind {
	case "channel":
		return "频道"
	case "group":
		return "群组"
	case "user":
		return "私聊"
	default:
		return "会话"
	}
}

func NewApp(deps Dependencies) *App {
	mux := http.NewServeMux()
	conversationSyncs := newConversationSyncManager(deps.Context, deps.Telegram)
	if deps.Auth != nil {
		deps.Auth.Register(mux)
	} else {
		mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"auth_enabled": false, "authenticated": true, "csrf_token": ""})
		})
		mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":         "ok",
			"version":        deps.Info.Version,
			"node_name":      deps.Info.NodeName,
			"platform":       runtime.GOOS,
			"fnos":           deps.DownloadRoots != nil,
			"allow_any_root": deps.AllowAnyDownloadRoot,
		})
	})
	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 20 {
			limit = 8
		}
		results := []searchResult{}
		if q == "" {
			writeJSON(w, http.StatusOK, map[string]any{"query": q, "results": results})
			return
		}
		accounts, err := deps.Telegram.Accounts()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		lower := strings.ToLower(q)
		// 会话与媒体按账号分别取前 limit 条，下载任务整体再取前 limit 条，
		// 保证单次响应规模可控，不会因为媒体表近十万行而拖慢顶栏输入。
		for _, acc := range accounts {
			if chats, err := deps.Catalog.ListChats(r.Context(), catalog.ChatQuery{AccountID: acc.ID, Query: q}); err == nil {
				for i, c := range chats {
					if i >= limit {
						break
					}
					sub := chatKindLabel(c.Kind)
					if c.Username != "" {
						sub += " · @" + c.Username
					}
					results = append(results, searchResult{Kind: "chat", Title: c.Title, Sub: sub, AccountID: acc.ID, ChatID: c.ID, ChatKind: c.Kind})
				}
			}
			if hits, err := deps.Catalog.SearchMediaGlobal(r.Context(), acc.ID, q, limit); err == nil {
				for _, h := range hits {
					results = append(results, searchResult{Kind: "media", Title: h.FileName, Sub: h.ChatTitle, AccountID: h.AccountID, ChatID: h.ChatID, MessageID: h.MessageID, MediaType: h.MediaType, Size: h.Size})
				}
			}
		}
		if tasks, err := deps.Queue.List(r.Context()); err == nil {
			n := 0
			for _, t := range tasks {
				if n >= limit {
					break
				}
				if !strings.Contains(strings.ToLower(t.FileName), lower) {
					continue
				}
				results = append(results, searchResult{Kind: "download", Title: t.FileName, Sub: string(t.Status), AccountID: t.AccountID, ChatID: t.ChatID, MessageID: t.MessageID})
				n++
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"query": q, "results": results})
	})
	registerRemoteRoutes(mux, deps, conversationSyncs)
	registerLibraryRoutes(mux, deps)
	registerDownloadTuningRoutes(mux, deps)
	mux.HandleFunc("GET /api/accounts", func(w http.ResponseWriter, _ *http.Request) {
		items, err := deps.Telegram.Accounts()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, items)
	})
	mux.HandleFunc("POST /api/accounts", func(w http.ResponseWriter, r *http.Request) {
		var c account.Credentials
		if !decodeJSON(w, r, &c) {
			return
		}
		if c.ProxyURL != "" || len(c.Proxies) != 0 || c.ActiveProxyID != "" || c.Disconnected {
			writeError(w, http.StatusBadRequest, fmt.Errorf("账号不接受代理策略，请在应用代理设置 /api/proxies 配置"))
			return
		}
		if strings.TrimSpace(c.ID) == "" {
			c.ID = "primary"
		}
		if err := c.ApplyDefaults(); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if err := deps.Telegram.SaveAccount(c); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, c.Public())
	})
	registerApplicationProxyRoutes(mux, deps)
	mux.HandleFunc("POST /api/accounts/{account}/start", func(w http.ResponseWriter, r *http.Request) {
		state, err := deps.Telegram.Start(r.Context(), r.PathValue("account"))
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("GET /api/accounts/{account}/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, deps.Telegram.Status(r.PathValue("account")))
	})
	mux.HandleFunc("POST /api/accounts/{account}/qr", func(w http.ResponseWriter, r *http.Request) {
		state, err := deps.Telegram.StartQR(r.Context(), r.PathValue("account"))
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusAccepted, state)
	})
	mux.HandleFunc("GET /api/accounts/{account}/qr.png", func(w http.ResponseWriter, r *http.Request) {
		state := deps.Telegram.Status(r.PathValue("account"))
		if state.QRURL == "" {
			writeError(w, http.StatusNotFound, fmt.Errorf("QR code is not ready"))
			return
		}
		png, err := qrcode.Encode(state.QRURL, qrcode.Medium, 256)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(png)
	})
	mux.HandleFunc("POST /api/accounts/{account}/phone", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Phone string `json:"phone"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		state, err := deps.Telegram.StartPhone(r.Context(), r.PathValue("account"), body.Phone)
		body.Phone = ""
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusAccepted, state)
	})
	mux.HandleFunc("POST /api/accounts/{account}/code", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code string `json:"code"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		state, err := deps.Telegram.SubmitCode(r.Context(), r.PathValue("account"), body.Code)
		body.Code = ""
		if err != nil {
			writeError(w, http.StatusUnauthorized, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("POST /api/accounts/{account}/password", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if body.Password == "" {
			writeError(w, http.StatusBadRequest, fmt.Errorf("password is required"))
			return
		}
		state, err := deps.Telegram.SubmitPassword(r.Context(), r.PathValue("account"), body.Password)
		body.Password = ""
		if err != nil {
			writeError(w, http.StatusUnauthorized, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("DELETE /api/accounts/{account}/session", func(w http.ResponseWriter, r *http.Request) {
		if err := deps.Telegram.Logout(r.Context(), r.PathValue("account")); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/accounts/{account}/chats/sync", func(w http.ResponseWriter, r *http.Request) {
		count, err := deps.Telegram.SyncChats(r.Context(), r.PathValue("account"))
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"synced": count})
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats", func(w http.ResponseWriter, r *http.Request) {
		q := catalog.ChatQuery{AccountID: r.PathValue("account"), Query: r.URL.Query().Get("q"), Kind: r.URL.Query().Get("kind")}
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
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/messages", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		q, err := parseMessageQuery(r, r.PathValue("account"), chatID)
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
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/topics", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		items, err := deps.Catalog.ListTopics(r.Context(), r.PathValue("account"), chatID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, items)
	})
	mux.HandleFunc("POST /api/accounts/{account}/chats/{chat}/media/sync", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		clientID, selection, err := conversationSelection(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusAccepted, conversationSyncs.start(r.PathValue("account"), chatID, clientID, selection))
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/media/sync", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, conversationSyncs.status(r.PathValue("account"), chatID))
	})
	mux.HandleFunc("GET /api/accounts/{account}/media", func(w http.ResponseWriter, r *http.Request) {
		q, err := mediaQuery(r, 0)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		items, total, err := deps.Catalog.SearchMedia(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "offset": q.Offset, "limit": q.Limit})
	})
	mux.HandleFunc("POST /api/accounts/{account}/media/selection", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Selected   bool                `json:"selected"`
			Items      *[]catalog.MediaRef `json:"items"`
			ChatIDs    []int64             `json:"chats"`
			Query      string              `json:"q"`
			Types      []string            `json:"types"`
			TopicID    int64               `json:"topic_id"`
			Downloaded *bool               `json:"downloaded"`
			MinSize    int64               `json:"min_size"`
			MaxSize    int64               `json:"max_size"`
			DateFrom   time.Time           `json:"date_from"`
			DateTo     time.Time           `json:"date_to"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		accountID := r.PathValue("account")
		var (
			n   int64
			err error
		)
		if body.Items != nil {
			n, err = deps.Catalog.SetSelectedRefs(r.Context(), accountID, *body.Items, body.Selected)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
		} else {
			n, err = deps.Catalog.SelectMatching(r.Context(), catalog.MediaQuery{
				AccountID:  accountID,
				ChatIDs:    body.ChatIDs,
				TopicID:    body.TopicID,
				Query:      body.Query,
				Types:      body.Types,
				Downloaded: body.Downloaded,
				MinSize:    body.MinSize,
				MaxSize:    body.MaxSize,
				DateFrom:   body.DateFrom,
				DateTo:     body.DateTo,
			}, body.Selected)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]int64{"updated": n})
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/media", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		q, err := mediaQuery(r, chatID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		items, total, err := deps.Catalog.SearchMedia(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "offset": q.Offset, "limit": q.Limit})
	})
	mux.HandleFunc("PUT /api/accounts/{account}/chats/{chat}/media/{message}/selection", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		messageID, ok := pathInt64(w, r, "message")
		if !ok {
			return
		}
		var body struct {
			Selected bool `json:"selected"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if err := deps.Catalog.SetSelected(r.Context(), r.PathValue("account"), chatID, messageID, body.Selected); err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/accounts/{account}/chats/{chat}/media/{message}/preview-context", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		messageID, ok := pathInt64(w, r, "message")
		if !ok {
			return
		}
		previewContext, err := deps.Catalog.PreviewContext(r.Context(), r.PathValue("account"), chatID, messageID)
		if err != nil {
			if errors.Is(err, catalog.ErrMediaPreviewNotFound) {
				writeError(w, http.StatusNotFound, err)
			} else {
				writeError(w, http.StatusInternalServerError, err)
			}
			return
		}
		writeJSON(w, http.StatusOK, previewContext)
	})
	mux.HandleFunc("POST /api/accounts/{account}/chats/{chat}/selection", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		var body struct {
			Selected   bool      `json:"selected"`
			MessageIDs *[]int64  `json:"message_ids"`
			Query      string    `json:"q"`
			Types      []string  `json:"types"`
			TopicID    int64     `json:"topic_id"`
			Downloaded *bool     `json:"downloaded"`
			MinSize    int64     `json:"min_size"`
			MaxSize    int64     `json:"max_size"`
			DateFrom   time.Time `json:"date_from"`
			DateTo     time.Time `json:"date_to"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		var n int64
		var err error
		if body.MessageIDs != nil {
			ids := *body.MessageIDs
			if len(ids) == 0 || len(ids) > 500 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("message_ids must contain 1 to 500 items"))
				return
			}
			seen := make(map[int64]struct{}, len(ids))
			for _, id := range ids {
				if id <= 0 {
					writeError(w, http.StatusBadRequest, fmt.Errorf("message_ids must be positive"))
					return
				}
				if _, exists := seen[id]; exists {
					writeError(w, http.StatusBadRequest, fmt.Errorf("message_ids must be unique"))
					return
				}
				seen[id] = struct{}{}
			}
			n, err = deps.Catalog.SetSelectedMany(r.Context(), r.PathValue("account"), chatID, ids, body.Selected)
		} else {
			n, err = deps.Catalog.SelectMatching(r.Context(), catalog.MediaQuery{AccountID: r.PathValue("account"), ChatID: chatID, TopicID: body.TopicID, Query: body.Query, Types: body.Types, Downloaded: body.Downloaded, MinSize: body.MinSize, MaxSize: body.MaxSize, DateFrom: body.DateFrom, DateTo: body.DateTo}, body.Selected)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"updated": n})
	})
	enqueueForAccount := func(w http.ResponseWriter, r *http.Request, defaultChatID int64, hasDefaultChat bool) {
		var body struct {
			MessageIDs     []int64            `json:"message_ids"`
			Items          []catalog.MediaRef `json:"items"`
			ChatIDs        []int64            `json:"chats"`
			Root           string             `json:"root"`
			Directory      *string            `json:"directory"`
			SaveAsDefault  bool               `json:"save_as_default"`
			FileName       string             `json:"file_name"`
			Flat           bool               `json:"flat"`
			StartPaused    bool               `json:"start_paused"`
			Prioritize     bool               `json:"prioritize"`
			ClearSelection bool               `json:"clear_selection"`
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid download options"))
				return
			}
		}
		var (
			root string
			ok   bool
		)
		if strings.TrimSpace(body.Root) != "" {
			root, ok = requestDownloadRootForWrite(w, r, deps, body.Root)
		} else {
			root, ok = requestDownloadRoot(w, r, deps)
		}
		if !ok {
			return
		}
		downloadDeletionMu.Lock()
		defer downloadDeletionMu.Unlock()
		if err := recoverDownloadTrash(r.Context(), root, deps.Queue); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		accountID := r.PathValue("account")
		var (
			items []catalog.Media
			err   error
		)
		if len(body.Items) > 0 {
			if len(body.Items) > 500 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("items must contain at most 500 media references"))
				return
			}
			seenRefs := make(map[catalog.MediaRef]struct{}, len(body.Items))
			items = make([]catalog.Media, 0, len(body.Items))
			for _, ref := range body.Items {
				if ref.ChatID == 0 || ref.MessageID <= 0 {
					writeError(w, http.StatusBadRequest, fmt.Errorf("invalid media reference"))
					return
				}
				if _, dup := seenRefs[ref]; dup {
					continue
				}
				seenRefs[ref] = struct{}{}
				m, getErr := deps.Catalog.GetMedia(r.Context(), accountID, ref.ChatID, ref.MessageID)
				if getErr != nil {
					writeError(w, http.StatusNotFound, fmt.Errorf("selected media %d:%d not found", ref.ChatID, ref.MessageID))
					return
				}
				items = append(items, m)
			}
		} else if len(body.MessageIDs) > 0 {
			if !hasDefaultChat {
				writeError(w, http.StatusBadRequest, fmt.Errorf("chat_id is required when using message_ids"))
				return
			}
			if len(body.MessageIDs) > 500 {
				writeError(w, http.StatusBadRequest, fmt.Errorf("message_ids must contain at most 500 items"))
				return
			}
			seenIDs := make(map[int64]struct{}, len(body.MessageIDs))
			items = make([]catalog.Media, 0, len(body.MessageIDs))
			for _, mid := range body.MessageIDs {
				if mid <= 0 {
					writeError(w, http.StatusBadRequest, fmt.Errorf("message_ids must be positive"))
					return
				}
				if _, dup := seenIDs[mid]; dup {
					continue
				}
				seenIDs[mid] = struct{}{}
				m, getErr := deps.Catalog.GetMedia(r.Context(), accountID, defaultChatID, mid)
				if getErr != nil {
					writeError(w, http.StatusNotFound, fmt.Errorf("selected media %d not found", mid))
					return
				}
				items = append(items, m)
			}
		} else if hasDefaultChat && len(body.ChatIDs) == 0 {
			items, err = deps.Catalog.ListSelected(r.Context(), accountID, defaultChatID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		} else {
			items, err = deps.Catalog.ListSelectedChats(r.Context(), accountID, body.ChatIDs)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		var (
			directory string
			relDir    string
		)
		if body.Directory != nil {
			targetDir, rel, resolveErr := resolveDownloadPath(root, *body.Directory)
			if resolveErr != nil || reservedDownloadPath(rel) {
				if resolveErr == nil {
					resolveErr = fmt.Errorf("directory path is reserved")
				}
				writeError(w, http.StatusBadRequest, resolveErr)
				return
			}
			info, statErr := os.Stat(targetDir)
			if statErr != nil || !info.IsDir() {
				writeError(w, http.StatusNotFound, fmt.Errorf("download directory not found"))
				return
			}
			directory = targetDir
			relDir = rel
		} else if strings.TrimSpace(body.Root) != "" {
			directory = root
			relDir = ""
		} else {
			directory, err = selectedDownloadDirectory(r.Context(), deps)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			relDir, _ = deps.Queue.GetSetting(r.Context(), downloadDirectorySetting)
		}
		if body.SaveAsDefault {
			if activeRoot, activeErr := activeDownloadRoot(r.Context(), deps); activeErr == nil && activeRoot == root {
				_ = deps.Queue.SetSetting(r.Context(), downloadDirectorySetting, relDir)
			} else {
				_ = deps.Queue.SetDownloadLocationUnlessActive(r.Context(), downloadRootSetting, root, downloadDirectorySetting, relDir)
			}
		}
		existingTasks, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		existingByID := make(map[string]queue.Task, len(existingTasks))
		maxPriority := 0
		for _, existing := range existingTasks {
			existingByID[existing.ID] = existing
			if existing.Priority > maxPriority {
				maxPriority = existing.Priority
			}
		}
		toAdd := make([]queue.Task, 0, len(items))
		targets := make([]string, 0, len(items))
		seenNew := make(map[string]struct{}, len(items))
		status := queue.StatusQueued
		if body.StartPaused {
			status = queue.StatusPaused
		}
		for _, m := range items {
			nameSource := m.FileName
			if len(items) == 1 && strings.TrimSpace(body.FileName) != "" {
				nameSource = body.FileName
			}
			filename := safeFileName(nameSource, m.MessageID)
			var target string
			if body.Flat {
				target = filepath.Join(directory, filename)
			} else {
				target = filepath.Join(directory, m.AccountID, strconv.FormatInt(m.ChatID, 10), filename)
			}
			if _, relTarget, checkErr := resolveDownloadPath(root, filepath.ToSlash(mustRelativePath(root, target))); checkErr != nil || relTarget == "" || reservedDownloadPath(relTarget) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid target download path"))
				return
			}
			task := queue.Task{ID: fmt.Sprintf("%s-%d-%d", m.AccountID, m.ChatID, m.MessageID), AccountID: m.AccountID, ChatID: m.ChatID, MessageID: m.MessageID, FileName: filename, TargetPath: target, TempPath: target + ".part", ExpectedSize: m.Size, Status: status}
			if existing, ok := existingByID[task.ID]; ok {
				if existing.AccountID != task.AccountID || existing.ChatID != task.ChatID || existing.MessageID != task.MessageID || existing.ExpectedSize != task.ExpectedSize {
					writeError(w, http.StatusConflict, fmt.Errorf("existing task source differs; inspect the task before retrying"))
					return
				}
				continue
			}
			if _, duplicate := seenNew[task.ID]; duplicate {
				continue
			}
			seenNew[task.ID] = struct{}{}
			toAdd = append(toAdd, task)
			targets = append(targets, target)
		}
		if body.Prioritize && len(toAdd) > 0 {
			for i := range toAdd {
				toAdd[i].Priority = maxPriority + len(toAdd) - i
			}
		}
		created := 0
		if len(toAdd) > 0 {
			unlockTargets, available := downloadguard.TryLockMany(targets)
			if !available {
				writeError(w, http.StatusConflict, fmt.Errorf("target file is busy; retry after its active download finishes"))
				return
			}
			var addErr error
			created, addErr = deps.Queue.AddBatch(r.Context(), toAdd)
			unlockTargets()
			if addErr != nil {
				writeError(w, http.StatusConflict, addErr)
				return
			}
		}
		if body.ClearSelection && len(items) > 0 {
			clearRefs := make([]catalog.MediaRef, 0, len(items))
			for _, m := range items {
				clearRefs = append(clearRefs, catalog.MediaRef{ChatID: m.ChatID, MessageID: m.MessageID})
			}
			_, _ = deps.Catalog.SetSelectedRefs(r.Context(), accountID, clearRefs, false)
		}
		if !body.StartPaused && created > 0 {
			deps.Scheduler.Notify()
		}
		writeJSON(w, http.StatusCreated, map[string]int{"created": created, "existing": len(items) - created, "selected": len(items)})
	}
	mux.HandleFunc("POST /api/accounts/{account}/downloads", func(w http.ResponseWriter, r *http.Request) {
		enqueueForAccount(w, r, 0, false)
	})
	mux.HandleFunc("POST /api/accounts/{account}/chats/{chat}/downloads", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathInt64(w, r, "chat")
		if !ok {
			return
		}
		enqueueForAccount(w, r, chatID, true)
	})
	mux.HandleFunc("GET /api/downloads", func(w http.ResponseWriter, r *http.Request) {
		items, err := deps.Queue.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if t, ok := deps.Scheduler.(downloadTuner); ok {
			writeJSON(w, http.StatusOK, withSpeeds(items, t.Stats().Speeds()))
			return
		}
		writeJSON(w, http.StatusOK, items)
	})
	mux.HandleFunc("POST /api/downloads/actions", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs         []string `json:"ids"`
			Action      string   `json:"action"`
			DeleteFiles *bool    `json:"delete_files,omitempty"`
		}
		if !decodeJSONLimit(w, r, &body, 256<<10) {
			return
		}
		if (body.Action != "delete" && body.Action != "pause" && body.Action != "start" && body.Action != "prioritize") || len(body.IDs) == 0 || len(body.IDs) > 1000 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("delete requires between 1 and 1000 task ids"))
			return
		}
		if body.Action == "prioritize" {
			updated, err := deps.Queue.Prioritize(r.Context(), body.IDs)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			deps.Scheduler.Notify()
			writeJSON(w, http.StatusOK, batchResult{Updated: int(updated), Unchanged: len(body.IDs) - int(updated), Results: []batchOutcome{}})
			return
		}
		if body.Action != "delete" {
			writeJSON(w, http.StatusOK, batchDownloadControl(r.Context(), deps, body.IDs, body.Action))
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
			if err != nil {
				writeError(w, http.StatusNotFound, fmt.Errorf("download task not found"))
				return
			}
			tasks = append(tasks, task)
		}
		if err := validateRemoteDownloadAction("delete", tasks); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		deleteFiles := body.DeleteFiles == nil || *body.DeleteFiles
		if err := deleteDownloadsWithOptions(r.Context(), deps, "", tasks, deleteFiles); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"updated": len(tasks)})
	})

	mux.HandleFunc("POST /api/downloads/{task}/action", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Action string `json:"action"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		var err error
		switch body.Action {
		case "pause":
			err = deps.Scheduler.Pause(r.Context(), r.PathValue("task"))
		case "resume":
			err = deps.Scheduler.Resume(r.Context(), r.PathValue("task"))
		case "cancel":
			err = deps.Scheduler.Cancel(r.Context(), r.PathValue("task"))
		case "retry":
			err = deps.Scheduler.Retry(r.Context(), r.PathValue("task"))
		default:
			writeError(w, http.StatusBadRequest, fmt.Errorf("unsupported action"))
			return
		}
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	content, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(content)))
	var handler http.Handler = mux
	if deps.Auth != nil {
		handler = deps.Auth.Protect(handler)
	}
	return &App{handler: sameOrigin(handler, deps.FrameAncestor), conversationSyncs: conversationSyncs}
}

func parseMessageQuery(r *http.Request, accountID string, chatID int64) (catalog.MessageQuery, error) {
	q := catalog.MessageQuery{
		AccountID: accountID,
		ChatID:    chatID,
		Query:     strings.TrimSpace(r.URL.Query().Get("q")),
		Limit:     100,
	}
	var err error
	if raw := r.URL.Query().Get("offset"); raw != "" {
		q.Offset, err = strconv.Atoi(raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		q.Limit, err = strconv.Atoi(raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("topic_id"); raw != "" {
		q.TopicID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("media_only"); raw != "" {
		q.MediaOnly, err = strconv.ParseBool(raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("downloaded"); raw != "" {
		v, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return q, parseErr
		}
		q.Downloaded = &v
	}
	return q, nil
}

func parseChatIDsParam(raw string) ([]int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 500 {
		return nil, fmt.Errorf("too many chats in filter")
	}
	out := make([]int64, 0, len(parts))
	seen := make(map[int64]struct{}, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil || id == 0 {
			return nil, fmt.Errorf("invalid chat id in chats filter")
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out, nil
}

func mediaQuery(r *http.Request, chatID int64) (catalog.MediaQuery, error) {
	q := catalog.MediaQuery{AccountID: r.PathValue("account"), ChatID: chatID, Query: r.URL.Query().Get("q"), Types: splitNonEmpty(r.URL.Query().Get("type")), Limit: 100}
	var err error
	if rawChats := r.URL.Query().Get("chats"); rawChats != "" {
		q.ChatIDs, err = parseChatIDsParam(rawChats)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		q.Offset, err = strconv.Atoi(raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		q.Limit, err = strconv.Atoi(raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("topic_id"); raw != "" {
		q.TopicID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("downloaded"); raw != "" {
		value, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return q, parseErr
		}
		q.Downloaded = &value
	}
	if raw := r.URL.Query().Get("min_size"); raw != "" {
		q.MinSize, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("max_size"); raw != "" {
		q.MaxSize, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("from"); raw != "" {
		q.DateFrom, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return q, err
		}
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		q.DateTo, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return q, err
		}
	}
	// 排序：sort 取值限于 name/type/size/date，dir 限于 asc/desc。
	// 非法值不做报错，交由 store 层回退到默认的日期倒序，
	// 避免旧客户端或手改 URL 直接拿到 400。
	q.Sort = r.URL.Query().Get("sort")
	q.SortDir = r.URL.Query().Get("dir")
	return q, nil
}
func splitNonEmpty(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := parts[:0]
	for _, v := range parts {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
func safeFileName(name string, messageID int64) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." {
		return fmt.Sprintf("message-%d.bin", messageID)
	}
	return name
}
func pathInt64(w http.ResponseWriter, r *http.Request, key string) (int64, bool) {
	v, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid %s", key))
		return 0, false
	}
	return v, true
}
func conversationSelection(r *http.Request) (string, uint64, error) {
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	rawSelection := strings.TrimSpace(r.URL.Query().Get("selection"))
	if clientID == "" && rawSelection == "" {
		return "", 0, nil
	}
	if clientID == "" || rawSelection == "" || len(clientID) > 64 {
		return "", 0, fmt.Errorf("client_id and selection must be provided together")
	}
	for _, char := range clientID {
		if char != '-' && char != '_' && (char < '0' || char > '9') && (char < 'A' || char > 'Z') && (char < 'a' || char > 'z') {
			return "", 0, fmt.Errorf("invalid client_id")
		}
	}
	selection, err := strconv.ParseUint(rawSelection, 10, 64)
	if err != nil || selection == 0 {
		return "", 0, fmt.Errorf("selection must be a positive integer")
	}
	return clientID, selection, nil
}
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONLimit(w, r, dst, 1<<20)
}
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, fmt.Errorf("Content-Type must be application/json"))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("JSON request is too large"))
			return false
		}
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON request"))
		return false
	}
	return true
}
func writeError(w http.ResponseWriter, status int, err error) {
	message := "request failed"
	if status < 500 && err != nil {
		message = err.Error()
	}
	writeJSON(w, status, map[string]string{"error": message})
}
func sameOrigin(next http.Handler, frameAncestor string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		ancestor := "'none'"
		if frameAncestor != "" {
			ancestor = frameAncestor
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors "+ancestor)
		if r.TLS != nil {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if raw := r.Header.Get("Origin"); raw != "" {
				origin, err := url.Parse(raw)
				if err != nil || !strings.EqualFold(origin.Host, r.Host) {
					writeError(w, http.StatusForbidden, fmt.Errorf("cross-origin mutation rejected"))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
