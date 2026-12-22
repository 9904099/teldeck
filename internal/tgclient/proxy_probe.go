package tgclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/9904099/teldeck/internal/netproxy"
)

// ProxyProbe is the last measured reachability of Telegram through a route.
// Error is a fixed category, never raw dialer text (which may include hosts
// or credentials).
type ProxyProbe struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checked_at"`
}

// Public production Telegram DC endpoints (DC2 and DC4 serve most users).
var defaultProbeTargets = []string{"149.154.167.51:443", "149.154.167.91:443", "149.154.175.53:443"}

const proxyProbeTimeout = 8 * time.Second

// TestApplicationProxy measures how long it takes to open a TCP connection to
// Telegram through the saved proxy (or directly for id "direct"). It never
// changes the active route or touches account connections.
func (s *Service) TestApplicationProxy(ctx context.Context, id string) (ProxyProbe, error) {
	s.appMu.Lock()
	if s.proxyErr != nil {
		s.appMu.Unlock()
		return ProxyProbe{}, fmt.Errorf("application proxy configuration unavailable")
	}
	raw := ""
	if id != "direct" {
		found := false
		for _, p := range s.proxy.Items {
			if p.ID == id {
				raw, found = p.URL, true
			}
		}
		if !found {
			s.appMu.Unlock()
			return ProxyProbe{}, fmt.Errorf("proxy not found")
		}
	}
	targets := s.probeTargets
	if len(targets) == 0 {
		targets = defaultProbeTargets
	}
	s.appMu.Unlock()

	result := probeRoute(ctx, raw, targets)

	s.appMu.Lock()
	defer s.appMu.Unlock()
	if s.proxyProbes == nil {
		s.proxyProbes = map[string]ProxyProbe{}
	}
	// The proxy may have been deleted or edited while the probe ran.
	if id == "direct" {
		s.proxyProbes[id] = result
	} else {
		for _, p := range s.proxy.Items {
			if p.ID == id && p.URL == raw {
				s.proxyProbes[id] = result
			}
		}
	}
	return result, nil
}

func probeRoute(ctx context.Context, raw string, targets []string) ProxyProbe {
	result := ProxyProbe{CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	dial, err := netproxy.DialFunc(raw)
	if err != nil {
		result.Error = "invalid_proxy"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, proxyProbeTimeout)
	defer cancel()
	type outcome struct {
		latency time.Duration
		err     error
	}
	outcomes := make(chan outcome, len(targets))
	for _, target := range targets {
		go func(target string) {
			started := time.Now()
			conn, err := dial(ctx, "tcp", target)
			if err == nil {
				_ = conn.Close()
			}
			outcomes <- outcome{latency: time.Since(started), err: err}
		}(target)
	}
	var firstErr error
	for range targets {
		o := <-outcomes
		if o.err == nil {
			if !result.OK || o.latency.Milliseconds() < result.LatencyMS {
				result.OK = true
				result.LatencyMS = max(1, o.latency.Milliseconds())
			}
			continue
		}
		if firstErr == nil {
			firstErr = o.err
		}
	}
	if !result.OK {
		result.Error = probeErrorClass(firstErr)
	}
	return result
}

func probeErrorClass(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	text := ""
	if err != nil {
		text = strings.ToLower(err.Error())
	}
	switch {
	case err == nil:
		return "failed"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &dnsErr):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "unreachable"
	case strings.Contains(text, "username/password") || strings.Contains(text, "authentication") || strings.Contains(text, "407"):
		return "auth_failed"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
