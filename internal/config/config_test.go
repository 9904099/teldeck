package config

import "testing"

func TestParseUsesSafeLocalDefaults(t *testing.T) {
	cfg, err := Parse(nil, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8787" {
		t.Fatalf("Listen = %q", cfg.Listen)
	}
	if cfg.RemoteListen != "" {
		t.Fatalf("RemoteListen = %q", cfg.RemoteListen)
	}
	if cfg.DataDir != "./data" || cfg.DownloadDir != "./downloads" {
		t.Fatalf("unexpected paths: data=%q downloads=%q", cfg.DataDir, cfg.DownloadDir)
	}
	if cfg.MaxConcurrent != 2 {
		t.Fatalf("MaxConcurrent = %d", cfg.MaxConcurrent)
	}
	if cfg.RetryLimit != 3 || cfg.SpeedLimit != 0 {
		t.Fatalf("retry=%d speed=%d", cfg.RetryLimit, cfg.SpeedLimit)
	}
}

func TestParseRejectsUnsafeConcurrency(t *testing.T) {
	_, err := Parse([]string{"--max-concurrent", "9"}, func(string) string { return "" })
	if err == nil {
		t.Fatal("expected concurrency validation error")
	}
}

func TestParseAcceptsEnvironmentAndFlagsOverrideIt(t *testing.T) {
	env := map[string]string{
		"TMD_LISTEN":                  "0.0.0.0:9000",
		"TMD_REMOTE_LISTEN":           "0.0.0.0:9001",
		"TMD_DATA_DIR":                "/state",
		"TMD_DOWNLOAD_DIR":            "/media",
		"TMD_MAX_CONCURRENT":          "3",
		"TMD_RETRY_LIMIT":             "5",
		"TMD_SPEED_LIMIT":             "1048576",
		"TMD_AUTH_USERNAME":           "admin",
		"TMD_AUTH_PASSWORD_HASH_FILE": "/run/secrets/tmd-password-hash",
		"TMD_AUTH_ALLOWED_ORIGIN":     "https://192.0.2.10:9000",
		"TMD_FRAME_ANCESTOR":          "https://nas.example.com",
		"TMD_AUTH_SECURE_COOKIE":      "true",
		"TMD_TLS_CERT_FILE":           "/run/secrets/tmd.crt",
		"TMD_TLS_KEY_FILE":            "/run/secrets/tmd.key",
	}
	cfg, err := Parse([]string{"--listen", "127.0.0.1:9999"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.RemoteListen != "0.0.0.0:9001" || cfg.DataDir != "/state" || cfg.DownloadDir != "/media" || cfg.MaxConcurrent != 3 || cfg.RetryLimit != 5 || cfg.SpeedLimit != 1048576 || cfg.AuthUsername != "admin" || cfg.AuthPasswordHashFile != "/run/secrets/tmd-password-hash" || cfg.AuthAllowedOrigin != "https://192.0.2.10:9000" || cfg.FrameAncestor != "https://nas.example.com" || !cfg.AuthSecureCookie || cfg.TLSCertFile != "/run/secrets/tmd.crt" || cfg.TLSKeyFile != "/run/secrets/tmd.key" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParseRejectsUnsafeFrameAncestor(t *testing.T) {
	for _, value := range []string{"http://nas.example.com", "https://nas.example.com/path", "https://*.example.com", "'self'", "https://nas.example.com https://evil.example"} {
		t.Run(value, func(t *testing.T) {
			if _, err := Parse([]string{"--frame-ancestor", value}, func(string) string { return "" }); err == nil {
				t.Fatal("expected exact HTTPS origin validation error")
			}
		})
	}
}

func TestParseRequiresAuthenticationForNonLoopbackListen(t *testing.T) {
	_, err := Parse([]string{"--listen", "0.0.0.0:8787"}, func(string) string { return "" })
	if err == nil {
		t.Fatal("expected authentication requirement")
	}
}

func TestParseRequiresCompleteAuthenticationConfiguration(t *testing.T) {
	env := map[string]string{"TMD_AUTH_USERNAME": "admin"}
	_, err := Parse(nil, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected password hash file requirement")
	}
}

func TestParseRejectsAuthenticationWithoutExplicitAllowedOrigin(t *testing.T) {
	env := map[string]string{
		"TMD_AUTH_USERNAME":           "admin",
		"TMD_AUTH_PASSWORD_HASH_FILE": "/run/secrets/tmd-password-hash",
	}
	if _, err := Parse(nil, func(key string) string { return env[key] }); err == nil {
		t.Fatal("expected allowed origin requirement")
	}
}

func TestParseDoesNotTrustLocalhostAsLoopback(t *testing.T) {
	if _, err := Parse([]string{"--listen", "localhost:8787"}, func(string) string { return "" }); err == nil {
		t.Fatal("expected hostname listen to fail closed")
	}
}

func TestParseRequiresTLSAndSecureCookieForNonLoopbackListen(t *testing.T) {
	env := map[string]string{
		"TMD_AUTH_USERNAME":           "admin",
		"TMD_AUTH_PASSWORD_HASH_FILE": "/run/secrets/tmd-password-hash",
		"TMD_AUTH_ALLOWED_ORIGIN":     "https://192.0.2.10:8787",
	}
	_, err := Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected TLS requirement")
	}
	env["TMD_TLS_CERT_FILE"] = "/run/secrets/tmd.crt"
	env["TMD_TLS_KEY_FILE"] = "/run/secrets/tmd.key"
	_, err = Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected Secure cookie requirement")
	}
	env["TMD_AUTH_SECURE_COOKIE"] = "true"
	if _, err = Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] }); err != nil {
		t.Fatalf("complete protected non-loopback config rejected: %v", err)
	}
}
