package fnosapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedAccessibleFoldersUsesFixedRequestAndDoesNotExposeToken(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "fnos.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/trimapp" || r.Header.Get("Authorization") != "Bearer secret-value" {
			t.Fatalf("unexpected request path=%s authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var request struct {
			Request string `json:"req"`
			AppName string `json:"appName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Request != "trim.file.getSharedAccessibleFolders" || request.AppName != "teldeck" {
			t.Fatalf("unexpected request: %+v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"paths":["/vol1/shared/music"]}}`))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })

	paths, err := (Client{SocketPath: socket, Token: func() string { return "secret-value" }}).SharedAccessibleFolders(context.Background())
	if err != nil || len(paths) != 1 || paths[0] != "/vol1/shared/music" {
		t.Fatalf("paths=%v err=%v", paths, err)
	}

	_, err = (Client{SocketPath: filepath.Join(t.TempDir(), "missing.sock"), Token: func() string { return "secret-value" }}).SharedAccessibleFolders(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("unsafe error: %v", err)
	}
}
