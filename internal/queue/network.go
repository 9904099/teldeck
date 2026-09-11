package queue

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"time"
)

// NetworkError marks a recoverable transport failure, never an authorization,
// source-identity, storage, or caller-cancellation failure. Its public text is
// deliberately fixed so proxy credentials and remote addresses cannot leak.
type NetworkError struct{ Cause error }

func (e *NetworkError) Error() string { return "network_unavailable" }
func (e *NetworkError) Unwrap() error { return e.Cause }
func IsNetworkError(err error) bool {
	var marked *NetworkError
	if errors.As(err, &marked) {
		return true
	}
	// An internal context cancellation must be explicitly classified by the
	// protocol adapter. A generic context.Canceled is not evidence of networking.
	if errors.Is(err, context.Canceled) {
		return false
	}
	// syscall.Errno implements net.Error even for EACCES/ENOSPC. Never
	// classify by interface membership alone, or disk failures wait forever.
	var path *os.PathError
	if errors.As(err, &path) || errors.Is(err, os.ErrPermission) {
		return false
	}
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &op) || errors.As(err, &dns) {
		return true
	}
	for _, cause := range []error{syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ETIMEDOUT, syscall.EPIPE} {
		if errors.Is(err, cause) {
			return true
		}
	}
	var n net.Error
	return (errors.As(err, &n) && n.Timeout()) || errors.Is(err, context.DeadlineExceeded)
}

var ErrSourceChanged = errors.New("source_changed")

const networkSchema = `CREATE TABLE IF NOT EXISTS download_source_identity (
 task_id TEXT PRIMARY KEY, source_id TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS download_source_delete AFTER DELETE ON downloads
BEGIN DELETE FROM download_source_identity WHERE task_id=OLD.id; END;
CREATE TABLE IF NOT EXISTS download_network_circuits (
 account_id TEXT PRIMARY KEY, token TEXT NOT NULL, attempt INTEGER NOT NULL DEFAULT 0, next_probe INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS download_network_insert AFTER INSERT ON downloads
WHEN NEW.status IN ('queued','retry_wait') AND EXISTS(SELECT 1 FROM download_network_circuits WHERE account_id=NEW.account_id)
BEGIN UPDATE downloads SET status='network_wait', last_error='network_unavailable' WHERE id=NEW.id; END;
CREATE TRIGGER IF NOT EXISTS download_network_queue AFTER UPDATE OF status ON downloads
WHEN NEW.status IN ('queued','retry_wait') AND EXISTS(SELECT 1 FROM download_network_circuits WHERE account_id=NEW.account_id)
BEGIN UPDATE downloads SET status='network_wait', last_error='network_unavailable' WHERE id=NEW.id; END;`

// WaitNetwork opens an account-wide circuit only while this worker still owns
// running state. Already in-flight peers may finish; no new peers are claimed.
func (s *Store) WaitNetwork(ctx context.Context, id string, downloaded int64, next time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO download_network_circuits(account_id,token,next_probe)
 SELECT account_id,lower(hex(randomblob(16))),? FROM downloads WHERE id=? AND status='running'
 ON CONFLICT(account_id) DO NOTHING`, next.UnixMilli(), id)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE downloads SET status='network_wait', last_error='network_unavailable', downloaded_bytes=CASE WHEN id=? THEN ? ELSE downloaded_bytes END, updated_at=?
 WHERE account_id=(SELECT account_id FROM downloads WHERE id=? AND status='running') AND (status IN ('queued','retry_wait') OR id=?)`, id, downloaded, time.Now().UTC().Format(time.RFC3339Nano), id, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type NetworkCircuit struct {
	AccountID, Token string
	Attempt          int
	NextProbe        time.Time
	Task             Task
}

func (s *Store) DueNetwork(ctx context.Context, now time.Time) ([]NetworkCircuit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.account_id,c.token,c.attempt,c.next_probe,
 (SELECT id FROM downloads WHERE account_id=c.account_id AND status='network_wait' ORDER BY (expected_size>0) DESC,seq LIMIT 1)
 FROM download_network_circuits c WHERE next_probe<=? AND EXISTS(SELECT 1 FROM downloads WHERE account_id=c.account_id AND status='network_wait') ORDER BY next_probe`, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	var out []NetworkCircuit
	for rows.Next() {
		var c NetworkCircuit
		var millis int64
		if err = rows.Scan(&c.AccountID, &c.Token, &c.Attempt, &millis, &c.Task.ID); err != nil {
			rows.Close()
			return nil, err
		}
		c.NextProbe = time.UnixMilli(millis)
		out = append(out, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Task, err = s.Get(ctx, out[i].Task.ID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
func (s *Store) DeferNetwork(ctx context.Context, c NetworkCircuit, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download_network_circuits SET attempt=attempt+1,next_probe=?,token=lower(hex(randomblob(16))) WHERE account_id=? AND token=?`, next.UnixMilli(), c.AccountID, c.Token)
	return err
}

// Release requires both the circuit generation and the exact probe candidate.
// Pause/cancel/delete/lifecycle changes invalidate a successful stale probe.
func (s *Store) ReleaseNetwork(ctx context.Context, c NetworkCircuit) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `DELETE FROM download_network_circuits WHERE account_id=? AND token=? AND EXISTS(SELECT 1 FROM downloads WHERE id=? AND status='network_wait' AND updated_at=?)`, c.AccountID, c.Token, c.Task.ID, c.Task.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE downloads SET status='queued',last_error='',updated_at=? WHERE account_id=? AND status='network_wait'`, time.Now().UTC().Format(time.RFC3339Nano), c.AccountID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}
func (s *Store) FinishNetworkTask(ctx context.Context, c NetworkCircuit, status Status, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=?,last_error=?,updated_at=? WHERE id=? AND status='network_wait' AND updated_at=? AND EXISTS(SELECT 1 FROM download_network_circuits WHERE account_id=? AND token=?)`, status, message, time.Now().UTC().Format(time.RFC3339Nano), c.Task.ID, c.Task.UpdatedAt.UTC().Format(time.RFC3339Nano), c.AccountID, c.Token)
	return err
}
func (s *Store) BlockRunning(ctx context.Context, id string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE downloads SET status='blocked_source_changed',last_error='source_changed',updated_at=? WHERE id=? AND status='running'`, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// BindSource pins the first validated remote identity before any bytes append.
// Legacy tasks acquire their initial pin from the existing catalog validation;
// bytes written before this migration have no independent historical File ID.
func (s *Store) BindSource(ctx context.Context, id, identity string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO download_source_identity(task_id,source_id)
 SELECT id,? FROM downloads WHERE id=? AND status IN ('running','network_wait') ON CONFLICT(task_id) DO NOTHING`, identity, id)
	if err != nil {
		return err
	}
	var pinned string
	if err = tx.QueryRowContext(ctx, `SELECT source_id FROM download_source_identity WHERE task_id=?`, id).Scan(&pinned); err != nil {
		return err
	}
	if pinned != identity {
		return ErrSourceChanged
	}
	return tx.Commit()
}

// Empty account means an application route change and withdraws every intent.
func (s *Store) SuspendNetworkAccount(ctx context.Context, account string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE downloads SET status='paused',last_error='connection_policy_changed',updated_at=? WHERE (?='' OR account_id=?) AND status IN ('queued','running','retry_wait','network_wait')`, time.Now().UTC().Format(time.RFC3339Nano), account, account)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM download_network_circuits WHERE (?='' OR account_id=?)`, account, account)
	if err != nil {
		return err
	}
	return tx.Commit()
}
