package tgclient

import (
	"context"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// downloadPoolSize is the number of dedicated MTProto connections opened per
// target DC for file chunks, so cross-DC and home-DC downloads alike spread
// parallel chunk requests across multiple TCP streams without blocking
// timeline, preview or login RPCs.
const downloadPoolSize = 4

// downloadPoolRetire keeps a failed auxiliary DC pool out of service for a
// while; downloads continue on the primary connection meanwhile.
const downloadPoolRetire = time.Minute

// downloadPoolInitTimeout bounds creating and authorizing a per-DC pool.
const downloadPoolInitTimeout = 20 * time.Second

type dcPoolEntry struct {
	pool telegram.CloseInvoker
	api  *tg.Client
}

// downloadAPIForDC returns a dedicated multi-connection invoker for dcID
// (0 means the account's home DC). It lazily creates and caches one pool per
// DC without holding dlMu across network handshakes, and returns nil if the
// pool is unavailable or retired so callers fall back to the primary client.
func (r *runner) downloadAPIForDC(ctx context.Context, dcID int) *tg.Client {
	if r == nil {
		return nil
	}
	homeDC := 0
	if r.client != nil {
		homeDC = r.client.Config().ThisDC
	}
	if dcID <= 0 {
		dcID = homeDC
	}
	for {
		r.dlMu.Lock()
		if entry := r.dlPools[dcID]; entry != nil {
			api := entry.api
			r.dlMu.Unlock()
			return api
		}
		if r.client == nil || time.Now().Before(r.dlRetiredUntil[dcID]) {
			r.dlMu.Unlock()
			return nil
		}
		if wait := r.dlCreating[dcID]; wait != nil {
			r.dlMu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		r.mu.RLock()
		runCtx := r.runCtx
		running := runCtx != nil && runCtx.Err() == nil && r.state.Status == "authorized"
		r.mu.RUnlock()
		if !running {
			r.dlMu.Unlock()
			return nil
		}
		if r.dlPools == nil {
			r.dlPools = map[int]*dcPoolEntry{}
		}
		if r.dlRetiredUntil == nil {
			r.dlRetiredUntil = map[int]time.Time{}
		}
		if r.dlCreating == nil {
			r.dlCreating = map[int]chan struct{}{}
		}
		wait := make(chan struct{})
		r.dlCreating[dcID] = wait
		r.dlMu.Unlock()

		var (
			pool telegram.CloseInvoker
			err  error
		)
		if dcID == 0 || (homeDC != 0 && dcID == homeDC) {
			pool, err = r.client.Pool(downloadPoolSize)
		} else {
			initCtx, cancel := context.WithTimeout(runCtx, downloadPoolInitTimeout)
			pool, err = r.client.DC(initCtx, dcID, downloadPoolSize)
			cancel()
		}

		r.dlMu.Lock()
		delete(r.dlCreating, dcID)
		close(wait)
		if err != nil {
			r.dlRetiredUntil[dcID] = time.Now().Add(downloadPoolRetire)
			r.dlMu.Unlock()
			return nil
		}
		// Runner may have stopped while DC transfer was in progress.
		if runCtx.Err() != nil {
			r.dlMu.Unlock()
			_ = pool.Close()
			return nil
		}
		api := tg.NewClient(pool)
		r.dlPools[dcID] = &dcPoolEntry{pool: pool, api: api}
		r.dlMu.Unlock()
		return api
	}
}

// retireDownloadPool closes the auxiliary pool for dcID after a transport failure.
func (r *runner) retireDownloadPool(dcID int) {
	if r == nil {
		return
	}
	if dcID <= 0 && r.client != nil {
		dcID = r.client.Config().ThisDC
	}
	r.dlMu.Lock()
	defer r.dlMu.Unlock()
	if r.dlRetiredUntil == nil {
		r.dlRetiredUntil = map[int]time.Time{}
	}
	r.dlRetiredUntil[dcID] = time.Now().Add(downloadPoolRetire)
	if entry := r.dlPools[dcID]; entry != nil {
		_ = entry.pool.Close()
		delete(r.dlPools, dcID)
	}
}

func (r *runner) closeDownloadPool() {
	if r == nil {
		return
	}
	r.dlMu.Lock()
	defer r.dlMu.Unlock()
	for dcID, entry := range r.dlPools {
		if entry != nil && entry.pool != nil {
			_ = entry.pool.Close()
		}
		delete(r.dlPools, dcID)
	}
}
