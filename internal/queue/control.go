package queue

import (
	"context"
	"strings"
	"time"
)

// ResumePolicyPaused re-queues tasks that a connection policy change paused
// (last_error = connection_policy_changed) for the given accounts. Manually
// paused tasks have an empty last_error and are never touched.
func (s *Store) ResumePolicyPaused(ctx context.Context, accounts []string) (int64, error) {
	if len(accounts) == 0 {
		return 0, nil
	}
	placeholders := make([]string, 0, len(accounts))
	args := []any{time.Now().UTC().Format(time.RFC3339Nano)}
	for _, account := range accounts {
		placeholders = append(placeholders, "?")
		args = append(args, account)
	}
	r, err := s.db.ExecContext(ctx, `UPDATE downloads SET status='queued',last_error='',retry_count=0,updated_at=?
 WHERE status='paused' AND last_error='connection_policy_changed' AND account_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// Prioritize moves waiting tasks ahead of every other waiting task while
// keeping their relative order. Running or finished tasks are unaffected.
func (s *Store) Prioritize(ctx context.Context, ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var top int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(priority),0) FROM downloads`).Scan(&top); err != nil {
		return 0, err
	}
	var updated int64
	// Earlier IDs get the higher priority so the requested order is kept.
	// updated_at is left alone: network probes use it as a generation token.
	for i, id := range ids {
		r, err := tx.ExecContext(ctx, `UPDATE downloads SET priority=? WHERE id=? AND status IN ('queued','paused','retry_wait','network_wait','failed','canceled')`, top+int64(len(ids)-i), id)
		if err != nil {
			return 0, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return 0, err
		}
		updated += n
	}
	return updated, tx.Commit()
}

// StatusCounts reports how many tasks are in each status.
func (s *Store) StatusCounts(ctx context.Context) (map[Status]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status,COUNT(*) FROM downloads GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Status]int{}
	for rows.Next() {
		var status Status
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		out[status] = count
	}
	return out, rows.Err()
}
