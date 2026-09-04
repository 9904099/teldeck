package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestRemoteAPIOnlyExposesMobileRoutes(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	tests := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/health", http.StatusNoContent},
		{http.MethodPost, "/api/device-pairings/claim", http.StatusNoContent},
		{http.MethodGet, "/api/remote/node", http.StatusNoContent},
		{http.MethodPost, "/api/remote/downloads", http.StatusNoContent},
		{http.MethodGet, "/login.html", http.StatusNotFound},
		{http.MethodPost, "/api/auth/login", http.StatusNotFound},
		{http.MethodPost, "/api/device-pairings", http.StatusNotFound},
		{http.MethodGet, "/api/devices", http.StatusNotFound},
	}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		remoteAPIOnly(next).ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != test.want {
			t.Fatalf("%s %s: status=%d want=%d", test.method, test.path, recorder.Code, test.want)
		}
	}
}

func TestHTTPServerHasBoundedTimeouts(t *testing.T) {
	server := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if server.ReadHeaderTimeout <= 0 || server.ReadTimeout <= 0 || server.WriteTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatalf("timeouts are not bounded: %+v", server)
	}
}

func TestEnsureDirTightensExistingPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureDir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("mode=%#o", got)
	}
}

func TestHashPasswordProducesBcryptWithoutEchoingPassword(t *testing.T) {
	var output bytes.Buffer
	if err := hashPassword(strings.NewReader("correct horse battery staple\n"), &output); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSpace(output.String())
	if strings.Contains(hash, "correct horse battery staple") {
		t.Fatal("password leaked to output")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("correct horse battery staple")); err != nil {
		t.Fatalf("invalid bcrypt hash: %v", err)
	}
}

func TestLoadPasswordHashRejectsLoosePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password.bcrypt")
	if err := os.WriteFile(path, []byte("$2a$12$012345678901234567890u12345678901234567890123456789012"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPasswordHash(path); err == nil {
		t.Fatal("expected loose permission rejection")
	}
}

func TestValidateTLSFilesRejectsLoosePrivateKey(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	if err := os.WriteFile(certPath, []byte("certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("private-key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateTLSFiles(certPath, keyPath); err == nil {
		t.Fatal("expected loose TLS private key permission rejection")
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateTLSFiles(certPath, keyPath); err != nil {
		t.Fatalf("valid TLS file permissions rejected: %v", err)
	}
}
