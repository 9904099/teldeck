package downloadguard

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestTryLockManyReleasesPartialAcquisitionAndReferences(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	release := Lock(b)
	if unlock, ok := TryLockMany([]string{b, a, a}); ok {
		unlock()
		t.Fatal("acquired busy target")
	}
	if unlock, ok := TryLockMany([]string{a}); !ok {
		t.Fatal("partial acquisition leaked")
	} else {
		unlock()
		unlock()
	}
	release()
	if unlock, ok := TryLockMany([]string{b, a}); !ok {
		t.Fatal("released targets still busy")
	} else {
		unlock()
	}
	registry.Lock()
	defer registry.Unlock()
	if registry.entries[a] != nil || registry.entries[b] != nil {
		t.Fatal("registry reference leak")
	}
}

func TestTryLockAndBlockingLockShareExclusion(t *testing.T) {
	target := filepath.Join(t.TempDir(), "file")
	var wg sync.WaitGroup
	active := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				unlock, ok := TryLockMany([]string{target})
				if !ok {
					unlock = Lock(target)
				}
				active++
				if active != 1 {
					t.Error("overlapping ownership")
				}
				active--
				unlock()
			}
		}()
	}
	wg.Wait()
}
