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

func TestParseAcceptsTeldeckEnvironmentAndFlagsOverrideIt(t *testing.T) {
	env := map[string]string{
		"TELDECK_LISTEN":                  "0.0.0.0:9000",
		"TELDECK_REMOTE_LISTEN":           "0.0.0.0:9001",
		"TELDECK_DATA_DIR":                "/state",
		"TELDECK_DOWNLOAD_DIR":            "/media",
		"TELDECK_MAX_CONCURRENT":          "3",
		"TELDECK_RETRY_LIMIT":             "5",
		"TELDECK_SPEED_LIMIT":             "1048576",
		"TELDECK_AUTH_USERNAME":           "admin",
		"TELDECK_AUTH_PASSWORD_HASH_FILE": "/run/secrets/teldeck-password-hash",
		"TELDECK_AUTH_ALLOWED_ORIGIN":     "https://192.0.2.10:9000",
		"TELDECK_FRAME_ANCESTOR":          "https://nas.example.com",
		"TELDECK_AUTH_SECURE_COOKIE":      "true",
		"TELDECK_TLS_CERT_FILE":           "/run/secrets/teldeck.crt",
		"TELDECK_TLS_KEY_FILE":            "/run/secrets/teldeck.key",
	}
	cfg, err := Parse([]string{"--listen", "127.0.0.1:9999"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.RemoteListen != "0.0.0.0:9001" || cfg.DataDir != "/state" || cfg.DownloadDir != "/media" || cfg.MaxConcurrent != 3 || cfg.RetryLimit != 5 || cfg.SpeedLimit != 1048576 || cfg.AuthUsername != "admin" || cfg.AuthPasswordHashFile != "/run/secrets/teldeck-password-hash" || cfg.AuthAllowedOrigin != "https://192.0.2.10:9000" || cfg.FrameAncestor != "https://nas.example.com" || !cfg.AuthSecureCookie || cfg.TLSCertFile != "/run/secrets/teldeck.crt" || cfg.TLSKeyFile != "/run/secrets/teldeck.key" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParsePrefersTeldeckEnvAndFallsBackToLegacyTMD(t *testing.T) {
	env := map[string]string{
		"TELDECK_DATA_DIR": "/teldeck-state",
		"TMD_DATA_DIR":     "/legacy-state",
		"TMD_DOWNLOAD_DIR": "/legacy-downloads",
		"TMD_RETRY_LIMIT":  "4",
	}
	cfg, err := Parse(nil, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "/teldeck-state" || cfg.DownloadDir != "/legacy-downloads" || cfg.RetryLimit != 4 {
		t.Fatalf("unexpected fallback config: %+v", cfg)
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
	env := map[string]string{"TELDECK_AUTH_USERNAME": "admin"}
	_, err := Parse(nil, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected password hash file requirement")
	}
}

func TestParseRejectsAuthenticationWithoutExplicitAllowedOrigin(t *testing.T) {
	env := map[string]string{
		"TELDECK_AUTH_USERNAME":           "admin",
		"TELDECK_AUTH_PASSWORD_HASH_FILE": "/run/secrets/teldeck-password-hash",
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
		"TELDECK_AUTH_USERNAME":           "admin",
		"TELDECK_AUTH_PASSWORD_HASH_FILE": "/run/secrets/teldeck-password-hash",
		"TELDECK_AUTH_ALLOWED_ORIGIN":     "https://192.0.2.10:8787",
	}
	_, err := Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected TLS requirement")
	}
	env["TELDECK_TLS_CERT_FILE"] = "/run/secrets/teldeck.crt"
	env["TELDECK_TLS_KEY_FILE"] = "/run/secrets/teldeck.key"
	_, err = Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("expected Secure cookie requirement")
	}
	env["TELDECK_AUTH_SECURE_COOKIE"] = "true"
	if _, err = Parse([]string{"--listen", "0.0.0.0:8787"}, func(key string) string { return env[key] }); err != nil {
		t.Fatalf("complete protected non-loopback config rejected: %v", err)
	}
}
