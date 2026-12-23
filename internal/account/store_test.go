package account

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCredentialStorePersistsSecretsWithOwnerOnlyPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	store := NewStore(dir)
	want := Credentials{ID: "primary", Label: "主账号", APIID: 12345, APIHash: "secret-hash", ProxyURL: "socks5://user:pass@127.0.0.1:1080"}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load("primary")
	if err != nil {
		t.Fatal(err)
	}
	want.Proxies = []Proxy{{ID: "legacy", Label: "原有代理", URL: want.ProxyURL}}
	want.ActiveProxyID = "legacy"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	info, err := os.Stat(filepath.Join(dir, "primary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	public := got.Public()
	if public.APIConfigured != true || public.CustomAPI != true || public.ProxyConfigured != true || public.APIHash != "" || public.ProxyURL != "" {
		t.Fatalf("public leaked or incomplete: %+v", public)
	}
}

func TestCredentialStoreAppliesBuiltInDefaultAPICredentialsWhenOmitted(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Save(Credentials{ID: "primary"}); err != nil {
		t.Fatalf("save default credentials failed: %v", err)
	}
	got, err := store.Load("primary")
	if err != nil {
		t.Fatalf("load primary: %v", err)
	}
	defID, defHash := DefaultAPICredentials()
	if got.APIID != defID || got.APIHash != defHash || got.Label != "主账号" {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	pub := got.Public()
	if !pub.APIConfigured || pub.CustomAPI || pub.APIHash != "" {
		t.Fatalf("unexpected public view for built-in credentials: %+v", pub)
	}
}

func TestCredentialStoreRejectsUnsafeAccountIDAndMissingAPIFields(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, c := range []Credentials{{ID: "../escape", APIID: 1, APIHash: "x"}, {ID: "valid", APIID: 0, APIHash: "x"}, {ID: "valid", APIID: 1}} {
		if err := store.Save(c); err == nil {
			t.Fatalf("expected validation failure for %+v", c)
		}
	}
}

func TestCredentialStoreListsAccountsWithoutSecrets(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, c := range []Credentials{{ID: "b", Label: "B", APIID: 2, APIHash: "b"}, {ID: "a", Label: "A", APIID: 1, APIHash: "a"}} {
		if err := store.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("list = %+v", got)
	}
}
