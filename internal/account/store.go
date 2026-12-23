package account

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// BuiltInDesktopAPIID and BuiltInDesktopAPIHash are the public open-source
	// Telegram Desktop client parameters used when the user does not supply
	// custom my.telegram.org developer credentials.
	BuiltInDesktopAPIID   = 2040
	BuiltInDesktopAPIHash = "b18441a1ff607e10a989891a5462e627"
)

// DefaultAPICredentials returns the default API ID and API Hash, honoring
// TELDECK_DEFAULT_API_ID / TELDECK_DEFAULT_API_HASH overrides when both are valid.
func DefaultAPICredentials() (int, string) {
	rawID := strings.TrimSpace(os.Getenv("TELDECK_DEFAULT_API_ID"))
	rawHash := strings.TrimSpace(os.Getenv("TELDECK_DEFAULT_API_HASH"))
	if rawID != "" && rawHash != "" {
		if id, err := strconv.Atoi(rawID); err == nil && id > 0 {
			return id, rawHash
		}
	}
	return BuiltInDesktopAPIID, BuiltInDesktopAPIHash
}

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
	CustomAPI       bool   `json:"custom_api"`
	ProxyConfigured bool   `json:"-"`
	APIHash         string `json:"-"`
	ProxyURL        string `json:"-"`
}

func (c Credentials) Public() Public {
	defID, defHash := DefaultAPICredentials()
	configured := c.APIID > 0 && c.APIHash != ""
	custom := configured && (c.APIID != defID || c.APIHash != defHash)
	return Public{
		ID:              c.ID,
		Label:           c.Label,
		APIConfigured:   configured,
		CustomAPI:       custom,
		ProxyConfigured: c.ProxyURL != "",
	}
}

// ApplyDefaults normalizes account metadata and populates built-in default
// API credentials when both api_id and api_hash are omitted. Partial custom
// credentials (only api_id or only api_hash) remain a validation error.
func (c *Credentials) ApplyDefaults() error {
	c.ID = strings.TrimSpace(c.ID)
	c.Label = strings.TrimSpace(c.Label)
	c.APIHash = strings.TrimSpace(c.APIHash)
	if !validID.MatchString(c.ID) {
		return fmt.Errorf("invalid account id")
	}
	if c.APIID == 0 && c.APIHash == "" {
		c.APIID, c.APIHash = DefaultAPICredentials()
	} else if c.APIID <= 0 || c.APIHash == "" {
		return fmt.Errorf("both api_id and api_hash are required when specifying custom API credentials")
	}
	if c.Label == "" {
		if c.ID == "primary" {
			c.Label = "主账号"
		} else {
			c.Label = c.ID
		}
	}
	return nil
}

type Store struct{ dir string }

func NewStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) Save(c Credentials) error {
	if err := c.ApplyDefaults(); err != nil {
		return err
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
	if c.APIID == 0 && c.APIHash == "" {
		c.APIID, c.APIHash = DefaultAPICredentials()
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
