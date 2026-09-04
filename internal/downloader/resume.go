package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/9904099/teldeck/internal/downloadguard"
	"github.com/9904099/teldeck/internal/queue"
)

type Source interface {
	Size() int64
	ReadAt([]byte, int64) (int, error)
}

type Worker struct {
	store      *queue.Store
	chunkSize  int
	speedLimit int64
}

const (
	progressPersistBytes    = 4 * 1024 * 1024
	progressPersistInterval = time.Second
)

func New(store *queue.Store, chunkSize int) *Worker {
	return NewWithRate(store, chunkSize, 0)
}

func NewWithRate(store *queue.Store, chunkSize int, speedLimit int64) *Worker {
	return &Worker{store: store, chunkSize: chunkSize, speedLimit: speedLimit}
}

func (w *Worker) Run(ctx context.Context, taskID string, source Source) error {
	task, err := w.store.Get(ctx, taskID)
	if err != nil {
		return err
	}
	unlock := downloadguard.Lock(task.TargetPath)
	defer unlock()
	if source.Size() != task.ExpectedSize {
		err := fmt.Errorf("source size changed: expected %d, got %d", task.ExpectedSize, source.Size())
		_ = w.store.Update(ctx, task.ID, task.DownloadedBytes, queue.StatusBlockedSourceChanged, err.Error())
		return err
	}
	if info, statErr := os.Stat(task.TargetPath); statErr == nil {
		if info.Size() != task.ExpectedSize {
			err := fmt.Errorf("existing target size differs from expected source")
			_ = w.store.Update(ctx, task.ID, task.DownloadedBytes, queue.StatusBlockedSourceChanged, err.Error())
			return err
		}
		if task.DownloadedBytes != task.ExpectedSize {
			err := fmt.Errorf("existing target is not owned by a fully downloaded task")
			_ = w.store.Update(ctx, task.ID, task.DownloadedBytes, queue.StatusBlockedSourceChanged, err.Error())
			return err
		}
		completed, err := w.store.CompleteRunning(ctx, task.ID, task.ExpectedSize)
		if err != nil {
			return err
		}
		if !completed {
			return context.Canceled
		}
		return nil
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	if err := os.MkdirAll(filepath.Dir(task.TempPath), 0o750); err != nil {
		return err
	}
	file, err := os.OpenFile(task.TempPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	offset := info.Size()
	if offset > task.ExpectedSize {
		file.Close()
		err := fmt.Errorf("part file is larger than expected source")
		_ = w.store.Update(ctx, task.ID, offset, queue.StatusBlockedSourceChanged, err.Error())
		return err
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		file.Close()
		return err
	}
	updated, err := w.store.UpdateProgress(ctx, task.ID, offset)
	if err != nil {
		file.Close()
		return err
	}
	if !updated {
		file.Close()
		return fmt.Errorf("download task is not running")
	}
	buf := make([]byte, w.chunkSize)
	started := time.Now()
	lastPersistedOffset := offset
	lastPersistedAt := started
	var downloadedThisRun int64
	for offset < task.ExpectedSize {
		if err := ctx.Err(); err != nil {
			file.Close()
			return err
		}
		n, readErr := source.ReadAt(buf, offset)
		if n > 0 {
			written, writeErr := file.Write(buf[:n])
			if writeErr != nil {
				file.Close()
				return writeErr
			}
			if written != n {
				file.Close()
				return io.ErrShortWrite
			}
			offset += int64(n)
			downloadedThisRun += int64(n)
			if offset < task.ExpectedSize && (offset-lastPersistedOffset >= progressPersistBytes || time.Since(lastPersistedAt) >= progressPersistInterval) {
				updated, err := w.store.UpdateProgress(ctx, task.ID, offset)
				if err != nil {
					file.Close()
					return err
				}
				if !updated {
					file.Close()
					return context.Canceled
				}
				lastPersistedOffset = offset
				lastPersistedAt = time.Now()
			}
			if w.speedLimit > 0 {
				expected := time.Duration(downloadedThisRun * int64(time.Second) / w.speedLimit)
				if delay := expected - time.Since(started); delay > 0 {
					timer := time.NewTimer(delay)
					select {
					case <-ctx.Done():
						timer.Stop()
						file.Close()
						return ctx.Err()
					case <-timer.C:
					}
				}
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			file.Close()
			return readErr
		}
		if n == 0 {
			file.Close()
			return io.ErrUnexpectedEOF
		}
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	updated, err = w.store.UpdateProgress(ctx, task.ID, offset)
	if err != nil {
		return err
	}
	if !updated {
		return context.Canceled
	}
	if err := os.Rename(task.TempPath, task.TargetPath); err != nil {
		return err
	}
	completed, err := w.store.CompleteRunning(ctx, task.ID, offset)
	if err != nil {
		return err
	}
	if !completed {
		return context.Canceled
	}
	return nil
}
