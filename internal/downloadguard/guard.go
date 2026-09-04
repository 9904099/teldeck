package downloadguard

import (
	"path/filepath"
	"sort"
	"sync"
)

type entry struct {
	mu   sync.Mutex
	refs int
}

var registry = struct {
	sync.Mutex
	entries map[string]*entry
}{entries: make(map[string]*entry)}

// Lock serializes filesystem and queue-state transitions for one download target.
func Lock(target string) func() {
	return LockMany([]string{target})
}

// LockMany acquires target locks in a stable order to avoid deadlocks.
func LockMany(targets []string) func() {
	keys := make([]string, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		key, err := filepath.Abs(target)
		if err != nil {
			key = filepath.Clean(target)
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	entries := make([]*entry, 0, len(keys))
	for _, key := range keys {
		registry.Lock()
		item := registry.entries[key]
		if item == nil {
			item = &entry{}
			registry.entries[key] = item
		}
		item.refs++
		registry.Unlock()
		item.mu.Lock()
		entries = append(entries, item)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(entries) - 1; i >= 0; i-- {
				entries[i].mu.Unlock()
				registry.Lock()
				entries[i].refs--
				if entries[i].refs == 0 {
					delete(registry.entries, keys[i])
				}
				registry.Unlock()
			}
		})
	}
}
