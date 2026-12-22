package remote

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPairingCodeIsSingleUseAndBindsTelegramIdentity(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "remote.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	ctx := context.Background()
	pairing, err := store.CreatePairing(ctx, "primary", 10001, "飞牛 NAS", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if pairing.Code == "" || pairing.ExpiresAt.Before(time.Now()) {
		t.Fatalf("invalid pairing: %+v", pairing)
	}
	if _, _, err := store.Claim(ctx, pairing.Code, "Xiaomi 15", 42); err == nil {
		t.Fatal("pairing accepted a different Telegram user")
	}
	token, device, err := store.Claim(ctx, pairing.Code, "Xiaomi 15", 10001)
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || device.AccountID != "primary" || device.UserID != 10001 {
		t.Fatalf("invalid claim: token=%q device=%+v", token, device)
	}
	if _, _, err := store.Claim(ctx, pairing.Code, "second phone", 10001); err == nil {
		t.Fatal("pairing code was reusable")
	}
	authenticated, err := store.Authenticate(ctx, token)
	if err != nil || authenticated.ID != device.ID {
		t.Fatalf("authenticate: device=%+v err=%v", authenticated, err)
	}
	if err := store.Revoke(ctx, device.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(ctx, token); err == nil {
		t.Fatal("revoked token remained valid")
	}
}

func TestExpiredPairingCodeCannotBeClaimed(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "remote.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	pairing, err := store.CreatePairing(context.Background(), "primary", 10001, "NAS", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if _, _, err := store.Claim(context.Background(), pairing.Code, "phone", 10001); err == nil {
		t.Fatal("expired pairing code was accepted")
	}
}

func TestPairingCodeAllowsCodeOnlyClaimWithoutLocalTelegramLogin(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "remote.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	pairing, err := store.CreatePairing(ctx, "primary", 10001, "Teldeck Host", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	token, device, err := store.Claim(ctx, pairing.Code, "Android Client", 0)
	if err != nil {
		t.Fatalf("code-only claim failed: %v", err)
	}
	if token == "" || device.AccountID != "primary" || device.UserID != 10001 {
		t.Fatalf("unexpected claimed device: %+v", device)
	}
	if _, _, err := store.Claim(ctx, pairing.Code, "Second Client", 0); err == nil {
		t.Fatal("single-use pairing code was reused")
	}
}
