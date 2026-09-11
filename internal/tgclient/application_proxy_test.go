package tgclient

import (
	"context"
	"encoding/json"
	"github.com/9904099/teldeck/internal/account"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplicationMigrationIsOfflineLosslessAndFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name         string
		urls         []string
		disconnected []bool
		want         string
		count        int
	}{
		{"same", []string{"socks5://127.0.0.1:1", "socks5://127.0.0.1:1"}, nil, "enabled", 2},
		{"mixed", []string{"socks5://127.0.0.1:1", ""}, nil, "migration_required", 2},
		{"multiple", []string{"socks5://127.0.0.1:1", "socks5://127.0.0.1:2"}, nil, "migration_required", 3},
		{"disconnected", []string{"socks5://127.0.0.1:1", "socks5://127.0.0.1:1"}, []bool{true, true}, "disconnected", 2},
		{"conflict", []string{"socks5://127.0.0.1:1", "socks5://127.0.0.1:1"}, []bool{true, false}, "migration_required", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := account.NewStore(filepath.Join(dir, "accounts"))
			before := map[string]string{}
			for i, raw := range tc.urls {
				id := string(rune('a' + i))
				c := account.Credentials{ID: id, APIID: 1, APIHash: "fixture", ProxyURL: raw, Proxies: []account.Proxy{{ID: "extra", Label: "backup", URL: "http://u:secret@127.0.0.1:3"}}}
				if tc.disconnected != nil {
					c.Disconnected = tc.disconnected[i]
				}
				if err := store.Save(c); err != nil {
					t.Fatal(err)
				}
				b, _ := os.ReadFile(filepath.Join(dir, "accounts", id+".json"))
				before[id] = string(b)
			}
			s := NewService(context.Background(), store, nil, dir)
			view, err := s.ApplicationProxies()
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			var v struct {
				State string
				Items []ProxyView
			}
			if err = json.Unmarshal(b, &v); err != nil {
				t.Fatal(err)
			}
			if v.State != tc.want || len(v.Items) != tc.count || len(s.runners) != 0 {
				t.Fatalf("migration=%s runners=%d", b, len(s.runners))
			}
			if strings.Contains(string(b), "secret") {
				t.Fatal("credential leak")
			}
			for id, old := range before {
				b, _ := os.ReadFile(filepath.Join(dir, "accounts", id+".json"))
				if string(b) != old {
					t.Fatal("legacy changed")
				}
			}
			path := filepath.Join(dir, "proxy", "settings.json")
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("file mode", err)
			}
			directory, err := os.Stat(filepath.Dir(path))
			if err != nil || directory.Mode().Perm() != 0700 {
				t.Fatal("dir mode", err)
			}
			if _, err = s.ApplicationProxies(); err != nil {
				t.Fatal(err)
			}
			after, _ := os.Stat(path)
			if !after.ModTime().Equal(info.ModTime()) {
				t.Fatal("GET rewrote config")
			}
		})
	}
}
