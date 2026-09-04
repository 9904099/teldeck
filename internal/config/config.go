package config

import (
	"flag"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

type Config struct {
	Listen               string
	RemoteListen         string
	DataDir              string
	DownloadDir          string
	MaxConcurrent        int
	RetryLimit           int
	SpeedLimit           int64
	AuthUsername         string
	AuthPasswordHashFile string
	AuthAllowedOrigin    string
	FrameAncestor        string
	AuthSecureCookie     bool
	TLSCertFile          string
	TLSKeyFile           string
}

func Parse(args []string, getenv func(string) string) (Config, error) {
	cfg := Config{
		Listen:        envOr(getenv, "TMD_LISTEN", "127.0.0.1:8787"),
		DataDir:       envOr(getenv, "TMD_DATA_DIR", "./data"),
		DownloadDir:   envOr(getenv, "TMD_DOWNLOAD_DIR", "./downloads"),
		MaxConcurrent: 2,
		RetryLimit:    3,
	}
	if raw := getenv("TMD_MAX_CONCURRENT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TMD_MAX_CONCURRENT: %w", err)
		}
		cfg.MaxConcurrent = n
	}
	if raw := getenv("TMD_RETRY_LIMIT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TMD_RETRY_LIMIT: %w", err)
		}
		cfg.RetryLimit = n
	}
	if raw := getenv("TMD_SPEED_LIMIT"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("TMD_SPEED_LIMIT: %w", err)
		}
		cfg.SpeedLimit = n
	}
	cfg.AuthUsername = strings.TrimSpace(getenv("TMD_AUTH_USERNAME"))
	cfg.RemoteListen = strings.TrimSpace(getenv("TMD_REMOTE_LISTEN"))
	cfg.AuthPasswordHashFile = strings.TrimSpace(getenv("TMD_AUTH_PASSWORD_HASH_FILE"))
	cfg.AuthAllowedOrigin = strings.TrimSpace(getenv("TMD_AUTH_ALLOWED_ORIGIN"))
	cfg.FrameAncestor = strings.TrimSpace(getenv("TMD_FRAME_ANCESTOR"))
	cfg.TLSCertFile = strings.TrimSpace(getenv("TMD_TLS_CERT_FILE"))
	cfg.TLSKeyFile = strings.TrimSpace(getenv("TMD_TLS_KEY_FILE"))
	if raw := getenv("TMD_AUTH_SECURE_COOKIE"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TMD_AUTH_SECURE_COOKIE: %w", err)
		}
		cfg.AuthSecureCookie = value
	}
	fs := flag.NewFlagSet("teldeck", flag.ContinueOnError)
	fs.StringVar(&cfg.Listen, "listen", cfg.Listen, "HTTP listen address")
	fs.StringVar(&cfg.RemoteListen, "remote-listen", cfg.RemoteListen, "optional HTTP listen address for the mobile remote API")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "persistent state directory")
	fs.StringVar(&cfg.DownloadDir, "download-dir", cfg.DownloadDir, "download directory")
	fs.IntVar(&cfg.MaxConcurrent, "max-concurrent", cfg.MaxConcurrent, "maximum concurrent downloads (1-8)")
	fs.IntVar(&cfg.RetryLimit, "retry-limit", cfg.RetryLimit, "automatic retry limit (0-10)")
	fs.Int64Var(&cfg.SpeedLimit, "speed-limit", cfg.SpeedLimit, "per-file speed limit in bytes per second (0 is unlimited)")
	fs.StringVar(&cfg.AuthUsername, "auth-username", cfg.AuthUsername, "application login username")
	fs.StringVar(&cfg.AuthPasswordHashFile, "auth-password-hash-file", cfg.AuthPasswordHashFile, "owner-only bcrypt password hash file")
	fs.StringVar(&cfg.AuthAllowedOrigin, "auth-allowed-origin", cfg.AuthAllowedOrigin, "exact browser origin allowed to submit login requests")
	fs.StringVar(&cfg.FrameAncestor, "frame-ancestor", cfg.FrameAncestor, "optional exact HTTPS origin allowed to embed the application")
	fs.BoolVar(&cfg.AuthSecureCookie, "auth-secure-cookie", cfg.AuthSecureCookie, "mark the application session cookie Secure (requires HTTPS)")
	fs.StringVar(&cfg.TLSCertFile, "tls-cert-file", cfg.TLSCertFile, "TLS certificate file")
	fs.StringVar(&cfg.TLSKeyFile, "tls-key-file", cfg.TLSKeyFile, "owner-only TLS private key file")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if cfg.MaxConcurrent < 1 || cfg.MaxConcurrent > 8 {
		return Config{}, fmt.Errorf("max-concurrent must be between 1 and 8")
	}
	if cfg.RetryLimit < 0 || cfg.RetryLimit > 10 {
		return Config{}, fmt.Errorf("retry-limit must be between 0 and 10")
	}
	if cfg.SpeedLimit < 0 {
		return Config{}, fmt.Errorf("speed-limit cannot be negative")
	}
	if (cfg.AuthUsername == "") != (cfg.AuthPasswordHashFile == "") {
		return Config{}, fmt.Errorf("auth-username and auth-password-hash-file must be configured together")
	}
	if cfg.AuthUsername != "" && cfg.AuthAllowedOrigin == "" {
		return Config{}, fmt.Errorf("auth-allowed-origin is required when authentication is enabled")
	}
	if cfg.FrameAncestor != "" && !isExactHTTPSOrigin(cfg.FrameAncestor) {
		return Config{}, fmt.Errorf("frame-ancestor must be one exact HTTPS origin")
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return Config{}, fmt.Errorf("tls-cert-file and tls-key-file must be configured together")
	}
	if !isLoopbackListen(cfg.Listen) && cfg.AuthUsername == "" {
		return Config{}, fmt.Errorf("application authentication is required for non-loopback listen addresses")
	}
	if !isLoopbackListen(cfg.Listen) && cfg.TLSCertFile == "" {
		return Config{}, fmt.Errorf("TLS is required for non-loopback listen addresses")
	}
	if !isLoopbackListen(cfg.Listen) && !cfg.AuthSecureCookie {
		return Config{}, fmt.Errorf("Secure authentication cookie is required for non-loopback listen addresses")
	}
	return cfg, nil
}

func isExactHTTPSOrigin(value string) bool {
	origin, err := url.Parse(value)
	if err != nil || origin.Scheme != "https" || origin.Host == "" || origin.User != nil {
		return false
	}
	if origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	host := origin.Hostname()
	return host != "" && !strings.Contains(host, "*") && !strings.ContainsAny(value, " 	\r\n;'\"")
}

func isLoopbackListen(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		return value
	}
	return fallback
}
