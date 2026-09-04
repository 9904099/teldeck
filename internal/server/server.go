package server

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"

	"github.com/9904099/teldeck/internal/queue"
)

//go:embed web/*
var webFiles embed.FS

type Info struct {
	Version  string
	NodeName string
}

func New(store *queue.Store, info Info) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": info.Version})
	})
	mux.HandleFunc("GET /api/downloads", func(w http.ResponseWriter, r *http.Request) {
		tasks, err := store.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read download queue"})
			return
		}
		writeJSON(w, http.StatusOK, tasks)
	})
	content, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(content)))
	return mux
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
