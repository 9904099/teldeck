package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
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
	parallel   int
	limiter    *RateLimiter
	stats      *Stats
}

// Options configures one download attempt. Parallel is the number of chunk
// requests kept in flight for a single file; bytes are still appended to the
// .part file strictly in order, so its length remains the verified resume
// offset after any crash, pause or network failure.
type Options struct {
	ChunkSize  int
	SpeedLimit int64
	Parallel   int
	Limiter    *RateLimiter
	Stats      *Stats
}

const (
	progressPersistBytes    = 4 * 1024 * 1024
	progressPersistInterval = time.Second
)

func New(store *queue.Store, chunkSize int) *Worker {
	return NewWithRate(store, chunkSize, 0)
}

func NewWithRate(store *queue.Store, chunkSize int, speedLimit int64) *Worker {
	return NewWithOptions(store, Options{ChunkSize: chunkSize, SpeedLimit: speedLimit, Parallel: 1})
}

func NewWithOptions(store *queue.Store, opts Options) *Worker {
	if opts.ChunkSize < 1 {
		opts.ChunkSize = 512 * 1024
	}
	if opts.Parallel < 1 {
		opts.Parallel = 1
	}
	return &Worker{store: store, chunkSize: opts.ChunkSize, speedLimit: opts.SpeedLimit, parallel: opts.Parallel, limiter: opts.Limiter, stats: opts.Stats}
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
	w.stats.begin(task.ID)
	defer w.stats.end(task.ID)
	offset, err = w.transfer(ctx, task, source, file, offset)
	if err != nil {
		file.Close()
		return err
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

type chunkResult struct {
	data []byte
	n    int
	err  error
}

// transfer keeps up to w.parallel chunk reads in flight and appends completed
// chunks strictly in offset order. A failed or canceled chunk stops the run
// after every earlier chunk has been written, so the .part file never contains
// a gap and its length stays the authoritative resume offset.
func (w *Worker) transfer(ctx context.Context, task queue.Task, source Source, file *os.File, offset int64) (int64, error) {
	parallel := w.parallel
	if parallel < 1 {
		parallel = 1
	}
	fetchCtx, cancel := context.WithCancel(ctx)
	var fetchers sync.WaitGroup
	defer func() {
		cancel()
		fetchers.Wait()
	}()
	chunk := int64(w.chunkSize)
	next := offset
	pending := make([]chan chunkResult, 0, parallel)
	launch := func() {
		start := next
		size := chunk
		// Realign to chunk boundaries after resuming from an arbitrary offset so
		// later requests never straddle a Telegram 1 MiB window.
		if rem := start % chunk; rem != 0 {
			size = chunk - rem
		}
		if left := task.ExpectedSize - start; size > left {
			size = left
		}
		next += size
		result := make(chan chunkResult, 1)
		pending = append(pending, result)
		fetchers.Add(1)
		go func() {
			defer fetchers.Done()
			buf := make([]byte, size)
			n, err := readChunk(fetchCtx, source, buf, start)
			result <- chunkResult{data: buf, n: n, err: err}
		}()
	}
	started := time.Now()
	lastPersistedOffset := offset
	lastPersistedAt := started
	var downloadedThisRun int64
	for {
		if err := ctx.Err(); err != nil {
			return offset, err
		}
		for len(pending) < parallel && next < task.ExpectedSize {
			launch()
		}
		if len(pending) == 0 {
			return offset, nil
		}
		var got chunkResult
		select {
		case <-ctx.Done():
			return offset, ctx.Err()
		case got = <-pending[0]:
		}
		pending = pending[1:]
		if got.n > 0 {
			written, writeErr := file.Write(got.data[:got.n])
			if writeErr != nil {
				return offset, writeErr
			}
			if written != got.n {
				return offset, io.ErrShortWrite
			}
			offset += int64(got.n)
			downloadedThisRun += int64(got.n)
			w.stats.add(task.ID, int64(got.n))
			if offset < task.ExpectedSize && (offset-lastPersistedOffset >= progressPersistBytes || time.Since(lastPersistedAt) >= progressPersistInterval) {
				updated, err := w.store.UpdateProgress(ctx, task.ID, offset)
				if err != nil {
					return offset, err
				}
				if !updated {
					return offset, context.Canceled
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
						return offset, ctx.Err()
					case <-timer.C:
					}
				}
			}
			if err := w.limiter.WaitN(ctx, got.n); err != nil {
				return offset, err
			}
		}
		if got.err != nil && !errors.Is(got.err, io.EOF) {
			return offset, got.err
		}
		if got.n < len(got.data) {
			return offset, io.ErrUnexpectedEOF
		}
	}
}

// readChunk fills p from source, tolerating short reads. io.EOF before p is
// full is returned to the caller, which reports a truncated source.
func readChunk(ctx context.Context, source Source, p []byte, off int64) (int, error) {
	total := 0
	for total < len(p) {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := source.ReadAt(p[total:], off+int64(total))
		total += n
		if err != nil {
			if errors.Is(err, io.EOF) && total == len(p) {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			return total, io.ErrUnexpectedEOF
		}
	}
	return total, nil
}
