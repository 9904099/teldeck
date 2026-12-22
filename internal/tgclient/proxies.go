package tgclient

import (
	"context"
	"fmt"
)

type ProxyView struct {
	ID        string      `json:"id"`
	Label     string      `json:"label"`
	Address   string      `json:"address"`
	Active    bool        `json:"active"`
	State     string      `json:"state"`
	CheckedAt string      `json:"checked_at,omitempty"`
	Probe     *ProxyProbe `json:"probe,omitempty"`
}

func (s *Service) lockAccount(_ string) func() {
	s.appMu.Lock()
	return s.appMu.Unlock
}

// Caller holds lifecycle lock; keep the old runner registered until Run exits.
func (s *Service) stopRunner(ctx context.Context, id string) error {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return nil
	}
	if r.suppressed.CompareAndSwap(false, true) && r.suppressDone != nil {
		close(r.suppressDone)
	}
	r.cancel()
	select {
	case <-r.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	delete(s.runners, id)
	s.mu.Unlock()
	return nil
}

// Account-scoped APIs are deliberately fail-closed, not aliases to global writes.
func (s *Service) Proxies(string) ([]ProxyView, error) {
	return nil, fmt.Errorf("account proxy API retired")
}
func (s *Service) AddProxy(string, string, string) (ProxyView, error) {
	return ProxyView{}, fmt.Errorf("account proxy API retired")
}
func (s *Service) ConnectProxy(context.Context, string, string) (ProxyView, error) {
	return ProxyView{}, fmt.Errorf("account proxy API retired")
}
func (s *Service) DisconnectProxy(context.Context, string, string) (ProxyView, error) {
	return ProxyView{}, fmt.Errorf("account proxy API retired")
}
