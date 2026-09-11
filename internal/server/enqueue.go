package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/9904099/teldeck/internal/queue"
)

// Caller holds downloadDeletionMu: a duplicate must not wait behind the worker
// which owns its target for the entire download. Historical targets stay intact
// when the user changes the active download directory.
func downloadAlreadyQueued(ctx context.Context, store *queue.Store, task queue.Task) (bool, error) {
	existing, err := store.Get(ctx, task.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if existing.AccountID != task.AccountID || existing.ChatID != task.ChatID || existing.MessageID != task.MessageID || existing.ExpectedSize != task.ExpectedSize {
		return false, fmt.Errorf("existing task source differs; inspect the task before retrying")
	}
	return true, nil
}
