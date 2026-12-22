package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrUnauthorized     = errors.New("remote device token is invalid")
	ErrPairingInvalid   = errors.New("pairing code is invalid or expired")
	ErrIdentityMismatch = errors.New("Telegram account does not match the NAS account")
	ErrProtectedContent = errors.New("protected or self-destructing content cannot be downloaded")
)

type Pairing struct {
	Code      string    `json:"code"`
	AccountID string    `json:"account_id"`
	UserID    int64     `json:"telegram_user_id"`
	NodeName  string    `json:"node_name"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	AccountID string    `json:"account_id"`
	UserID    int64     `json:"telegram_user_id"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
}

type MediaReference struct {
	ChatID    int64 `json:"chat_id"`
	MessageID int64 `json:"message_id"`
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS remote_pairings(code_hash BLOB PRIMARY KEY,account_id TEXT NOT NULL,telegram_user_id INTEGER NOT NULL,node_name TEXT NOT NULL,expires_at TEXT NOT NULL,used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS remote_devices(id TEXT PRIMARY KEY,name TEXT NOT NULL,account_id TEXT NOT NULL,telegram_user_id INTEGER NOT NULL,token_hash BLOB NOT NULL UNIQUE,created_at TEXT NOT NULL,last_seen TEXT NOT NULL,revoked INTEGER NOT NULL DEFAULT 0);`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) CreatePairing(ctx context.Context, accountID string, userID int64, nodeName string, ttl time.Duration) (Pairing, error) {
	accountID, nodeName = strings.TrimSpace(accountID), strings.TrimSpace(nodeName)
	if accountID == "" || userID <= 0 || nodeName == "" || ttl <= 0 || ttl > 15*time.Minute {
		return Pairing{}, fmt.Errorf("invalid pairing request")
	}
	raw, err := randomBytes(10)
	if err != nil {
		return Pairing{}, err
	}
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	expires := time.Now().UTC().Add(ttl)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO remote_pairings(code_hash,account_id,telegram_user_id,node_name,expires_at) VALUES(?,?,?,?,?)`, tokenHash(code), accountID, userID, nodeName, expires.Format(time.RFC3339Nano)); err != nil {
		return Pairing{}, err
	}
	return Pairing{Code: code, AccountID: accountID, UserID: userID, NodeName: nodeName, ExpiresAt: expires}, nil
}

func (s *Store) Claim(ctx context.Context, code, deviceName string, userID int64) (string, Device, error) {
	code, deviceName = strings.TrimSpace(strings.ToUpper(code)), strings.TrimSpace(deviceName)
	if code == "" || deviceName == "" || len(deviceName) > 64 || userID < 0 {
		return "", Device{}, ErrPairingInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", Device{}, err
	}
	defer tx.Rollback()
	var accountID, expiresRaw string
	var expectedUserID int64
	var used bool
	err = tx.QueryRowContext(ctx, `SELECT account_id,telegram_user_id,expires_at,used FROM remote_pairings WHERE code_hash=?`, tokenHash(code)).Scan(&accountID, &expectedUserID, &expiresRaw, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return "", Device{}, ErrPairingInvalid
	}
	if err != nil {
		return "", Device{}, err
	}
	expires, parseErr := time.Parse(time.RFC3339Nano, expiresRaw)
	if parseErr != nil || used || !expires.After(time.Now().UTC()) {
		return "", Device{}, ErrPairingInvalid
	}
	if userID > 0 && expectedUserID != userID {
		return "", Device{}, ErrIdentityMismatch
	}
	claimedUserID := expectedUserID
	deviceRaw, err := randomBytes(12)
	if err != nil {
		return "", Device{}, err
	}
	tokenRaw, err := randomBytes(32)
	if err != nil {
		return "", Device{}, err
	}
	deviceID := base64.RawURLEncoding.EncodeToString(deviceRaw)
	token := base64.RawURLEncoding.EncodeToString(tokenRaw)
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `INSERT INTO remote_devices(id,name,account_id,telegram_user_id,token_hash,created_at,last_seen) VALUES(?,?,?,?,?,?,?)`, deviceID, deviceName, accountID, claimedUserID, tokenHash(token), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return "", Device{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE remote_pairings SET used=1 WHERE code_hash=? AND used=0`, tokenHash(code))
	if err != nil {
		return "", Device{}, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return "", Device{}, ErrPairingInvalid
	}
	if err := tx.Commit(); err != nil {
		return "", Device{}, err
	}
	return token, Device{ID: deviceID, Name: deviceName, AccountID: accountID, UserID: claimedUserID, CreatedAt: now, LastSeen: now}, nil
}

func (s *Store) Authenticate(ctx context.Context, token string) (Device, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Device{}, ErrUnauthorized
	}
	var device Device
	var createdRaw, seenRaw string
	err := s.db.QueryRowContext(ctx, `SELECT id,name,account_id,telegram_user_id,created_at,last_seen FROM remote_devices WHERE token_hash=? AND revoked=0`, tokenHash(token)).Scan(&device.ID, &device.Name, &device.AccountID, &device.UserID, &createdRaw, &seenRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrUnauthorized
	}
	if err != nil {
		return Device{}, err
	}
	device.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdRaw)
	device.LastSeen, _ = time.Parse(time.RFC3339Nano, seenRaw)
	now := time.Now().UTC()
	_, _ = s.db.ExecContext(ctx, `UPDATE remote_devices SET last_seen=? WHERE id=?`, now.Format(time.RFC3339Nano), device.ID)
	device.LastSeen = now
	return device, nil
}

func (s *Store) List(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,account_id,telegram_user_id,created_at,last_seen FROM remote_devices WHERE revoked=0 ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []Device{}
	for rows.Next() {
		var device Device
		var createdRaw, seenRaw string
		if err := rows.Scan(&device.ID, &device.Name, &device.AccountID, &device.UserID, &createdRaw, &seenRaw); err != nil {
			return nil, err
		}
		device.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdRaw)
		device.LastSeen, _ = time.Parse(time.RFC3339Nano, seenRaw)
		devices = append(devices, device)
	}
	return devices, rows.Err()
}

func (s *Store) Revoke(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE remote_devices SET revoked=1 WHERE id=? AND revoked=0`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func randomBytes(size int) ([]byte, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return nil, fmt.Errorf("generate random value: %w", err)
	}
	return value, nil
}

func tokenHash(value string) []byte {
	hash := sha256.Sum256([]byte(value))
	return hash[:]
}
