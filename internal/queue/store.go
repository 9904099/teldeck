package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Status string

const (
	StatusQueued               Status = "queued"
	StatusRunning              Status = "running"
	StatusPaused               Status = "paused"
	StatusCompleted            Status = "completed"
	StatusFailed               Status = "failed"
	StatusRetryWait            Status = "retry_wait"
	StatusNetworkWait          Status = "network_wait"
	StatusCanceled             Status = "canceled"
	StatusBlockedSourceChanged Status = "blocked_source_changed"
)

type Task struct {
	ID              string    `json:"id"`
	AccountID       string    `json:"account_id,omitempty"`
	ChatID          int64     `json:"chat_id,omitempty"`
	MessageID       int64     `json:"message_id,omitempty"`
	FileName        string    `json:"file_name"`
	TargetPath      string    `json:"target_path"`
	TempPath        string    `json:"temp_path"`
	ExpectedSize    int64     `json:"expected_size"`
	DownloadedBytes int64     `json:"downloaded_bytes"`
	Status          Status    `json:"status"`
	LastError       string    `json:"last_error,omitempty"`
	Priority        int       `json:"priority"`
	RetryCount      int       `json:"retry_count"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS downloads (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		id TEXT NOT NULL UNIQUE,
		account_id TEXT NOT NULL DEFAULT '',
		chat_id INTEGER NOT NULL DEFAULT 0,
		message_id INTEGER NOT NULL DEFAULT 0,
		file_name TEXT NOT NULL,
		target_path TEXT NOT NULL,
		temp_path TEXT NOT NULL,
		expected_size INTEGER NOT NULL,
		downloaded_bytes INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL,
		last_error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		priority INTEGER NOT NULL DEFAULT 0,
		retry_count INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);`); err != nil {
		db.Close()
		return nil, err
	}
	for _, migration := range []string{
		`ALTER TABLE downloads ADD COLUMN priority INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE downloads ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := db.Exec(migration); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(networkSchema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Add(ctx context.Context, task Task) error {
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `INSERT INTO downloads
		(id, account_id, chat_id, message_id, file_name, target_path, temp_path, expected_size, downloaded_bytes, status, last_error, created_at, updated_at, priority, retry_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.ID, task.AccountID, task.ChatID, task.MessageID, task.FileName, task.TargetPath, task.TempPath,
		task.ExpectedSize, task.DownloadedBytes, task.Status, task.LastError, task.CreatedAt.Format(time.RFC3339Nano), task.UpdatedAt.Format(time.RFC3339Nano), task.Priority, task.RetryCount)
	return err
}

func (s *Store) AddBatch(ctx context.Context, tasks []Task) (int, error) {
	if len(tasks) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	created := 0
	for _, task := range tasks {
		now := time.Now().UTC()
		if task.CreatedAt.IsZero() {
			task.CreatedAt = now
		}
		task.UpdatedAt = now
		result, err := tx.ExecContext(ctx, `INSERT INTO downloads
			(id, account_id, chat_id, message_id, file_name, target_path, temp_path, expected_size, downloaded_bytes, status, last_error, created_at, updated_at, priority, retry_count)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
			task.ID, task.AccountID, task.ChatID, task.MessageID, task.FileName, task.TargetPath, task.TempPath,
			task.ExpectedSize, task.DownloadedBytes, task.Status, task.LastError, task.CreatedAt.Format(time.RFC3339Nano), task.UpdatedAt.Format(time.RFC3339Nano), task.Priority, task.RetryCount)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		created += int(n)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return created, nil
}

func (s *Store) Get(ctx context.Context, id string) (Task, error) {
	return scanTask(s.db.QueryRowContext(ctx, selectColumns+` WHERE id = ?`, id))
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// SetDownloadLocationUnlessActive atomically persists the active download
// location (root + directory settings). The historical empty-queue gate is
// gone: completed/failed/paused/canceled tasks never block a switch because
// they keep their absolute targets. Only active (running/queued/retry_wait)
// tasks block switching to avoid racing the scheduler's in-flight work.
func (s *Store) SetDownloadLocationUnlessActive(ctx context.Context, rootKey, root, directoryKey, directory string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads WHERE status IN ('running','queued','retry_wait','network_wait')`).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("active download tasks are running; wait for them to finish or pause/cancel them before changing the fnOS directory")
	}
	for key, value := range map[string]string{rootKey: root, directoryKey: directory} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) List(ctx context.Context) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, selectColumns+` ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := make([]Task, 0)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) DeleteCompleted(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		task, err := scanTask(tx.QueryRowContext(ctx, selectColumns+` WHERE id=? AND status=?`, id, StatusCompleted))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media SET downloaded=0 WHERE account_id=? AND chat_id=? AND message_id=?`, task.AccountID, task.ChatID, task.MessageID); err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE id=? AND status=?`, id, StatusCompleted)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("completed download task %q changed during deletion", id)
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteInactiveForAccount(ctx context.Context, accountID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		task, err := scanTask(tx.QueryRowContext(ctx, selectColumns+` WHERE id=? AND account_id=? AND status NOT IN (?, ?, ?)`, id, accountID, StatusRunning, StatusRetryWait, StatusNetworkWait))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("inactive download task %q not found", id)
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media SET downloaded=0 WHERE account_id=? AND chat_id=? AND message_id=?`, task.AccountID, task.ChatID, task.MessageID); err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE id=? AND account_id=? AND status NOT IN (?, ?, ?)`, id, accountID, StatusRunning, StatusRetryWait, StatusNetworkWait)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("download task %q changed during deletion", id)
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteInactive(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		task, err := scanTask(tx.QueryRowContext(ctx, selectColumns+` WHERE id=? AND status NOT IN (?, ?, ?)`, id, StatusRunning, StatusRetryWait, StatusNetworkWait))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("inactive download task %q not found", id)
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media SET downloaded=0 WHERE account_id=? AND chat_id=? AND message_id=?`, task.AccountID, task.ChatID, task.MessageID); err != nil && !strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE id=? AND status NOT IN (?, ?, ?)`, id, StatusRunning, StatusRetryWait, StatusNetworkWait)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("download task %q changed during deletion", id)
		}
	}
	return tx.Commit()
}

func (s *Store) Update(ctx context.Context, id string, downloaded int64, status Status, lastError string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET downloaded_bytes = ?, status = ?, last_error = ?, updated_at = ? WHERE id = ?`, downloaded, status, lastError, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("download task %q not found", id)
	}
	return nil
}

func (s *Store) UpdateProgress(ctx context.Context, id string, downloaded int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET downloaded_bytes = ?, updated_at = ? WHERE id = ? AND status = ?`, downloaded, time.Now().UTC().Format(time.RFC3339Nano), id, StatusRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) CompleteRunning(ctx context.Context, id string, downloaded int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET downloaded_bytes = ?, status = ?, last_error = '', updated_at = ? WHERE id = ? AND status = ?`, downloaded, StatusCompleted, time.Now().UTC().Format(time.RFC3339Nano), id, StatusRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	_, mediaErr := s.db.ExecContext(ctx, `UPDATE media SET downloaded=1 WHERE (account_id,chat_id,message_id)=(SELECT account_id,chat_id,message_id FROM downloads WHERE id=?)`, id)
	if mediaErr != nil && !strings.Contains(strings.ToLower(mediaErr.Error()), "no such table") {
		return true, mediaErr
	}
	return true, nil
}

func (s *Store) RequeueRunning(ctx context.Context, id string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET status = ?, last_error = '', updated_at = ? WHERE id = ? AND status = ?`, StatusQueued, time.Now().UTC().Format(time.RFC3339Nano), id, StatusRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// FailRunning preserves a user transition racing the worker's error handling.
func (s *Store) FailRunning(ctx context.Context, id, lastError string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET status = ?, last_error = ?, updated_at = ? WHERE id = ? AND status = ?`, StatusFailed, lastError, time.Now().UTC().Format(time.RFC3339Nano), id, StatusRunning)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) SetStatus(ctx context.Context, id string, status Status, lastError string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET status = ?, last_error = ?, updated_at = ? WHERE id = ?`, status, lastError, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("download task %q not found", id)
	}
	return nil
}

func (s *Store) ClaimNext(ctx context.Context) (Task, bool, error) {
	row := s.db.QueryRowContext(ctx, `UPDATE downloads SET status = ?, last_error = '', updated_at = ?
		WHERE id = (SELECT id FROM downloads WHERE status = ? AND NOT EXISTS (SELECT 1 FROM download_network_circuits c WHERE c.account_id=downloads.account_id) ORDER BY priority DESC, seq ASC LIMIT 1)
		AND status = ? RETURNING `+selectColumnsReturning,
		StatusRunning, time.Now().UTC().Format(time.RFC3339Nano), StatusQueued, StatusQueued)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, false, nil
	}
	return task, err == nil, err
}

func (s *Store) Resume(ctx context.Context, id string) error {
	return s.transitionToQueued(ctx, id, []Status{StatusPaused, StatusFailed, StatusRetryWait})
}

func (s *Store) Retry(ctx context.Context, id string) error {
	return s.transitionToQueued(ctx, id, []Status{StatusFailed, StatusCanceled, StatusBlockedSourceChanged})
}

func (s *Store) ScheduleRetry(ctx context.Context, id, lastError string, retryLimit int) (Task, bool, error) {
	row := s.db.QueryRowContext(ctx, `UPDATE downloads SET status = ?, last_error = ?, retry_count = retry_count + 1, updated_at = ? WHERE id = ? AND status = ? AND retry_count < ? RETURNING `+selectColumnsReturning, StatusRetryWait, lastError, time.Now().UTC().Format(time.RFC3339Nano), id, StatusRunning, retryLimit)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, false, nil
	}
	return task, err == nil, err
}

// ReleaseRetry releases only the exact scheduled attempt. A stale timer must
// neither resume a user's paused task nor release a newer retry early.
func (s *Store) ReleaseRetry(ctx context.Context, task Task) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET status = ?, last_error = '', updated_at = ? WHERE id = ? AND status = ? AND retry_count = ? AND updated_at = ?`, StatusQueued, time.Now().UTC().Format(time.RFC3339Nano), task.ID, StatusRetryWait, task.RetryCount, task.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) transitionToQueued(ctx context.Context, id string, allowed []Status) error {
	placeholders := make([]string, len(allowed))
	args := []any{StatusQueued, "", time.Now().UTC().Format(time.RFC3339Nano), id}
	for i, status := range allowed {
		placeholders[i] = "?"
		args = append(args, status)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET status = ?, last_error = ?, updated_at = ? WHERE id = ? AND status IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("download task %q cannot be queued from current status", id)
	}
	return nil
}

func (s *Store) RecoverInterrupted(ctx context.Context) error {
	tasks, err := s.List(ctx)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.Status == StatusRetryWait {
			if err := s.Resume(ctx, task.ID); err != nil {
				return err
			}
			continue
		}
		if task.Status != StatusRunning {
			continue
		}
		var size int64
		info, statErr := os.Stat(task.TempPath)
		if statErr == nil {
			size = info.Size()
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		} else if targetInfo, targetErr := os.Lstat(task.TargetPath); targetErr == nil {
			if targetInfo.Mode().IsRegular() && targetInfo.Size() == task.ExpectedSize && task.DownloadedBytes == task.ExpectedSize {
				size = task.ExpectedSize
			}
		} else if !errors.Is(targetErr, os.ErrNotExist) {
			return targetErr
		}
		if err := s.Update(ctx, task.ID, size, StatusQueued, "recovered after interrupted process"); err != nil {
			return err
		}
	}
	return nil
}

const selectColumnsReturning = `id, account_id, chat_id, message_id, file_name, target_path, temp_path, expected_size, downloaded_bytes, status, last_error, created_at, updated_at, priority, retry_count`
const selectColumns = `SELECT ` + selectColumnsReturning + ` FROM downloads`

type scanner interface{ Scan(...any) error }

func scanTask(row scanner) (Task, error) {
	var task Task
	var created, updated string
	if err := row.Scan(&task.ID, &task.AccountID, &task.ChatID, &task.MessageID, &task.FileName, &task.TargetPath, &task.TempPath, &task.ExpectedSize, &task.DownloadedBytes, &task.Status, &task.LastError, &created, &updated, &task.Priority, &task.RetryCount); err != nil {
		return Task{}, err
	}
	var err error
	task.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return Task{}, err
	}
	task.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	return task, err
}
