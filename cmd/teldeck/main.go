package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/config"
	"github.com/9904099/teldeck/internal/fnosapi"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/9904099/teldeck/internal/scheduler"
	appserver "github.com/9904099/teldeck/internal/server"
	"github.com/9904099/teldeck/internal/tgclient"
	"golang.org/x/crypto/bcrypt"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "hash-password" {
		if err := hashPassword(os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	cfg, err := config.Parse(os.Args[1:], os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if cfg.TLSCertFile != "" {
		if err := validateTLSFiles(cfg.TLSCertFile, cfg.TLSKeyFile); err != nil {
			log.Fatal(err)
		}
	}
	if err := ensureDir(cfg.DataDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := ensureDir(cfg.DownloadDir, 0o750); err != nil {
		log.Fatal(err)
	}
	store, err := queue.Open(filepath.Join(cfg.DataDir, "state.sqlite3"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	catalogStore, err := catalog.Open(filepath.Join(cfg.DataDir, "state.sqlite3"))
	if err != nil {
		log.Fatal(err)
	}
	defer catalogStore.Close()
	remoteStore, err := remote.Open(filepath.Join(cfg.DataDir, "state.sqlite3"))
	if err != nil {
		log.Fatal(err)
	}
	defer remoteStore.Close()
	if err := store.RecoverInterrupted(context.Background()); err != nil {
		log.Fatal(err)
	}
	var rootProvider appserver.DownloadRootProvider
	if os.Getenv("TRIM_API_TOKEN") != "" {
		rootProvider = fnosapi.Client{}
	}
	dependencies := appserver.Dependencies{Queue: store, Catalog: catalogStore, Remote: remoteStore, DownloadDir: cfg.DownloadDir, DownloadRoots: rootProvider, Info: appserver.Info{Version: version}}
	if err := appserver.RecoverActiveDownloadDeletions(context.Background(), dependencies); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	accountStore := account.NewStore(filepath.Join(cfg.DataDir, "accounts"))
	telegramService := tgclient.NewService(ctx, accountStore, catalogStore, cfg.DataDir)
	downloadScheduler := scheduler.New(store, telegramService, scheduler.Options{MaxConcurrent: cfg.MaxConcurrent, ChunkSize: 512 * 1024, RetryLimit: cfg.RetryLimit, SpeedLimit: cfg.SpeedLimit})
	go downloadScheduler.Run(ctx)
	if accounts, listErr := accountStore.List(); listErr == nil {
		for _, configured := range accounts {
			go func(id string) {
				startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				_, _ = telegramService.Start(startCtx, id)
			}(configured.ID)
		}
	}
	var authenticator *appserver.Authenticator
	if cfg.AuthUsername != "" {
		passwordHash, loadErr := loadPasswordHash(cfg.AuthPasswordHashFile)
		if loadErr != nil {
			log.Fatal(loadErr)
		}
		authenticator, err = appserver.NewAuthenticator(appserver.AuthOptions{Username: cfg.AuthUsername, PasswordHash: passwordHash, AllowedOrigin: cfg.AuthAllowedOrigin, SecureCookie: cfg.AuthSecureCookie})
		if err != nil {
			log.Fatal(err)
		}
	}
	nodeName, err := os.Hostname()
	if err != nil || strings.TrimSpace(nodeName) == "" {
		nodeName = "Telegram Downloader"
	}
	dependencies.Context = ctx
	dependencies.Telegram = telegramService
	dependencies.Scheduler = downloadScheduler
	dependencies.Info.NodeName = nodeName
	dependencies.Auth = authenticator
	dependencies.FrameAncestor = cfg.FrameAncestor
	app := appserver.NewApp(dependencies)
	httpServer := newHTTPServer(cfg.Listen, app)
	var remoteHTTPServer *http.Server
	if cfg.RemoteListen != "" {
		remoteHTTPServer = newHTTPServer(cfg.RemoteListen, remoteAPIOnly(app))
		go func() {
			fmt.Printf("Telegram Media Downloader %s mobile API listening on http://%s\n", version, cfg.RemoteListen)
			if serveErr := remoteHTTPServer.ListenAndServe(); serveErr != nil && serveErr != http.ErrServerClosed {
				log.Printf("mobile API server: %v", serveErr)
				stop()
			}
		}()
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		if remoteHTTPServer != nil {
			_ = remoteHTTPServer.Shutdown(shutdownCtx)
		}
	}()
	scheme := "http"
	serve := httpServer.ListenAndServe
	if cfg.TLSCertFile != "" {
		scheme = "https"
		serve = func() error { return httpServer.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile) }
	}
	fmt.Printf("Telegram Media Downloader %s listening on %s://%s\n", version, scheme, cfg.Listen)
	if err := serve(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	stop()
	backgroundCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Shutdown(backgroundCtx); err != nil {
		log.Printf("background conversation shutdown: %v", err)
	}
}

func newHTTPServer(address string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func remoteAPIOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed := r.Method == http.MethodGet && r.URL.Path == "/api/health"
		allowed = allowed || r.Method == http.MethodPost && r.URL.Path == "/api/device-pairings/claim"
		allowed = allowed || strings.HasPrefix(r.URL.Path, "/api/remote/")
		if !allowed {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func ensureDir(path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func hashPassword(input io.Reader, output io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(input, 1025))
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if len(password) < 12 || len(password) > 72 || strings.ContainsAny(password, "\r\n") {
		return fmt.Errorf("password must be a single line between 12 and 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	password = ""
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	_, err = fmt.Fprintln(output, string(hash))
	return err
}

func loadPasswordHash(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read authentication password hash: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 512 {
		return nil, fmt.Errorf("authentication password hash must be a regular 0600 file no larger than 512 bytes")
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read authentication password hash: %w", err)
	}
	return []byte(strings.TrimSpace(string(value))), nil
}

func validateTLSFiles(certPath, keyPath string) error {
	certInfo, err := os.Stat(certPath)
	if err != nil {
		return fmt.Errorf("read TLS certificate: %w", err)
	}
	if !certInfo.Mode().IsRegular() || certInfo.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("TLS certificate must be a regular file not writable by group or others")
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil {
		return fmt.Errorf("read TLS private key: %w", err)
	}
	if !keyInfo.Mode().IsRegular() || keyInfo.Mode().Perm() != 0o600 {
		return fmt.Errorf("TLS private key must be a regular 0600 file")
	}
	return nil
}
