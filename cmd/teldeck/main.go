package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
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
	configureRuntimeNetworkEnv(cfg.DNSServers)
	if cfg.TLSCertFile != "" {
		if err := validateTLSFiles(cfg.TLSCertFile, cfg.TLSKeyFile); err != nil {
			log.Fatal(err)
		}
	}
	if err := ensureDir(cfg.DataDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := ensureDownloadDir(cfg.DownloadDir, 0o750); err != nil {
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
	allowAnyRoot := rootProvider == nil && !cfg.RestrictDownloadDir
	dependencies := appserver.Dependencies{Queue: store, Catalog: catalogStore, Remote: remoteStore, DownloadDir: cfg.DownloadDir, DownloadRoots: rootProvider, AllowAnyDownloadRoot: allowAnyRoot, Info: appserver.Info{Version: version}}
	if err := appserver.RecoverActiveDownloadDeletions(context.Background(), dependencies); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	accountStore := account.NewStore(filepath.Join(cfg.DataDir, "accounts"))
	telegramService := tgclient.NewService(ctx, accountStore, catalogStore, cfg.DataDir)
	tuning := appserver.LoadDownloadSettings(ctx, store, scheduler.Settings{MaxConcurrent: cfg.MaxConcurrent, Parallel: appserver.DefaultParallelChunks, GlobalSpeedLimit: 0})
	downloadScheduler := scheduler.New(store, telegramService, scheduler.Options{MaxConcurrent: tuning.MaxConcurrent, MaxWorkers: appserver.MaxDownloadWorkers, Parallel: tuning.Parallel, GlobalSpeedLimit: tuning.GlobalSpeedLimit, ChunkSize: appserver.DownloadChunkSize, RetryLimit: cfg.RetryLimit, SpeedLimit: cfg.SpeedLimit})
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
		nodeName = "Teldeck"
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
		go serveRemoteAPI(ctx, remoteHTTPServer, stop)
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
	fmt.Printf("Teldeck %s listening on %s://%s\n", version, scheme, cfg.Listen)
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

// serveRemoteAPI binds the optional overlay-bound mobile API without taking
// down the main HTTPS web server when the configured overlay IP is absent or
// still initializing (EADDRNOTAVAIL). It never falls back to another interface.
func serveRemoteAPI(ctx context.Context, srv *http.Server, onFatal func()) {
	const initialDelay = 5 * time.Second
	const maxDelay = 30 * time.Second
	delay := initialDelay
	warned := false
	for {
		if ctx.Err() != nil {
			return
		}
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", srv.Addr)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isAddrNotAvail(err) {
				if !warned {
					log.Printf("mobile API server: %s unavailable (%v); main web server continues, retrying in background", srv.Addr, err)
					warned = true
				}
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				delay = min(delay*2, maxDelay)
				continue
			}
			log.Printf("mobile API server: %v", err)
			if onFatal != nil {
				onFatal()
			}
			return
		}
		fmt.Printf("Teldeck %s mobile API listening on http://%s\n", version, ln.Addr().String())
		warned = false
		delay = initialDelay
		serveErr := srv.Serve(ln)
		if serveErr == nil || errors.Is(serveErr, http.ErrServerClosed) || ctx.Err() != nil {
			return
		}
		log.Printf("mobile API server: %v", serveErr)
		if onFatal != nil {
			onFatal()
		}
		return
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

func ensureDownloadDir(path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil && !errors.Is(err, os.ErrPermission) {
		return err
	}
	return nil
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
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) || info.Size() > 512 {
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
	if !certInfo.Mode().IsRegular() || (runtime.GOOS != "windows" && certInfo.Mode().Perm()&0o022 != 0) {
		return fmt.Errorf("TLS certificate must be a regular file not writable by group or others")
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil {
		return fmt.Errorf("read TLS private key: %w", err)
	}
	if !keyInfo.Mode().IsRegular() || (runtime.GOOS != "windows" && keyInfo.Mode().Perm() != 0o600) {
		return fmt.Errorf("TLS private key must be a regular 0600 file")
	}
	return nil
}
