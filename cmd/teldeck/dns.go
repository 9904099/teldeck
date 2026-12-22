package main

import (
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

var defaultFallbackDNS = []string{
	"223.5.5.5:53",
	"119.29.29.29:53",
	"1.1.1.1:53",
	"8.8.8.8:53",
}

func configureRuntimeNetworkEnv(dnsServers string) {
	if runtime.GOOS != "windows" && os.Getenv("SSL_CERT_DIR") == "" {
		if _, err := os.Stat("/etc/ssl/certs"); err != nil {
			var dirs []string
			for _, candidate := range []string{"/apex/com.android.conscrypt/cacerts", "/system/etc/security/cacerts"} {
				if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
					dirs = append(dirs, candidate)
				}
			}
			if len(dirs) > 0 {
				_ = os.Setenv("SSL_CERT_DIR", strings.Join(dirs, ":"))
			}
		}
	}

	servers := parseDNSServers(dnsServers)
	if len(servers) == 0 && runtime.GOOS != "windows" {
		if _, err := os.Stat("/etc/resolv.conf"); os.IsNotExist(err) {
			servers = defaultFallbackDNS
		}
	}
	if len(servers) == 0 {
		return
	}

	var rr atomic.Uint64
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			idx := int(rr.Add(1)-1) % len(servers)
			var lastErr error
			for i := 0; i < len(servers); i++ {
				target := servers[(idx+i)%len(servers)]
				conn, err := dialer.DialContext(ctx, network, target)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}

func parseDNSServers(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(part); err != nil {
			if ip := net.ParseIP(part); ip != nil {
				part = net.JoinHostPort(ip.String(), "53")
			} else {
				continue
			}
		}
		if !seen[part] {
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}
