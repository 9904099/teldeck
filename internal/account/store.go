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
	ID       string `json:"id"`
	Label    string `json:"label"`
	APIID    int    `json:"api_id"`
	APIHash  string `json:"api_hash"`
	ProxyURL string `json:"proxy_url,omitempty"`
}

type Public struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	APIConfigured   bool   `json:"api_configured"`
	ProxyConfigured bool   `json:"proxy_configured"`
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
