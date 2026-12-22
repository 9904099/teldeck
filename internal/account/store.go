package account

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type Credentials struct {
	ID            string  `json:"id"`
	Label         string  `json:"label"`
	APIID         int     `json:"api_id"`
	APIHash       string  `json:"api_hash"`
	ProxyURL      string  `json:"proxy_url,omitempty"`
	Proxies       []Proxy `json:"proxies,omitempty"`
	ActiveProxyID string  `json:"active_proxy_id,omitempty"`
	Disconnected  bool    `json:"disconnected,omitempty"`
}

type Proxy struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"proxy_url"`
}

// NormalizeProxies exposes legacy configuration without rewriting on reads.
func (c *Credentials) NormalizeProxies() {
	if c.ProxyURL == "" {
		c.ActiveProxyID = ""
		return
	}
	for _, p := range c.Proxies {
		if p.URL == c.ProxyURL {
			c.ActiveProxyID = p.ID
			return
		}
	}
	id := "legacy"
	for i := 0; ; i++ {
		used := false
		for _, p := range c.Proxies {
			if p.ID == id {
				used = true
				break
			}
		}
		if !used {
			break
		}
		id = fmt.Sprintf("legacy-%d", i)
	}
	c.Proxies = append(c.Proxies, Proxy{ID: id, Label: "原有代理", URL: c.ProxyURL})
	c.ActiveProxyID = id
}

type Public struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	APIConfigured   bool   `json:"api_configured"`
	ProxyConfigured bool   `json:"-"`
	APIHash         string `json:"-"`
	ProxyURL        string `json:"-"`
}

func (c Credentials) Public() Public {
	return Public{ID: c.ID, Label: c.Label, APIConfigured: c.APIID > 0 && c.APIHash != "", ProxyConfigured: c.ProxyURL != ""}
}

type Store struct{ dir string }

func NewStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) Save(c Credentials) error {
	if !validID.MatchString(c.ID) {
		return fmt.Errorf("invalid account id")
	}
	if c.APIID <= 0 || c.APIHash == "" {
		return fmt.Errorf("api_id and api_hash are required")
	}
	if c.Label == "" {
		c.Label = c.ID
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "."+c.ID+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, c.ID+".json"))
}

func (s *Store) Load(id string) (Credentials, error) {
	c, err := s.LoadLegacy(id)
	if err == nil {
		c.NormalizeProxies()
	}
	return c, err
}

// LoadLegacy preserves raw selection metadata for conflict-aware migration.
func (s *Store) LoadLegacy(id string) (Credentials, error) {
	if !validID.MatchString(id) {
		return Credentials{}, fmt.Errorf("invalid account id")
	}
	data, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
	if err != nil {
		return Credentials{}, err
	}
	var c Credentials
	if err := json.Unmarshal(data, &c); err != nil {
		return Credentials{}, err
	}
	if c.ID != id {
		return Credentials{}, fmt.Errorf("account id mismatch")
	}
	return c, nil
}

func (s *Store) List() ([]Public, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Public{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := make([]Public, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		id := e.Name()[:len(e.Name())-len(".json")]
		c, err := s.Load(id)
		if err != nil {
			return nil, err
		}
		result = append(result, c.Public())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func (s *Store) Delete(id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("invalid account id")
	}
	err := os.Remove(filepath.Join(s.dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
