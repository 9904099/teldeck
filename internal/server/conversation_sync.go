package server

import (
	"context"
	"errors"
	"sync"
	"time"
)

type conversationSyncKey struct {
	accountID string
	chatID    int64
}

type conversationSyncState struct {
	Status    string    `json:"status"`
	Indexed   int       `json:"indexed"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type conversationSyncManager struct {
	ctx         context.Context
	cancel      context.CancelFunc
	telegram    Telegram
	mu          sync.Mutex
	wg          sync.WaitGroup
	stopped     bool
	states      map[conversationSyncKey]conversationSyncState
	active      map[string]conversationActiveSync
	pending     map[string]conversationPendingSync
	generations map[conversationSyncKey]uint64
	clients     map[conversationClientKey]conversationClientSelection
	next        uint64
}

type conversationClientKey struct {
	accountID string
	clientID  string
}

type conversationClientSelection struct {
	sequence  uint64
	chatID    int64
	updatedAt time.Time
}

type conversationActiveSync struct {
	key        conversationSyncKey
	generation uint64
	cancel     context.CancelFunc
}

type conversationPendingSync struct {
	key        conversationSyncKey
	generation uint64
}

func newConversationSyncManager(ctx context.Context, telegram Telegram) *conversationSyncManager {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	return &conversationSyncManager{
		ctx:         ctx,
		cancel:      cancel,
		telegram:    telegram,
		states:      make(map[conversationSyncKey]conversationSyncState),
		active:      make(map[string]conversationActiveSync),
		pending:     make(map[string]conversationPendingSync),
		generations: make(map[conversationSyncKey]uint64),
		clients:     make(map[conversationClientKey]conversationClientSelection),
	}
}

func (m *conversationSyncManager) start(accountID string, chatID int64, clientID string, selection uint64) conversationSyncState {
	key := conversationSyncKey{accountID: accountID, chatID: chatID}
	m.mu.Lock()
	if m.stopped || m.ctx.Err() != nil {
		state := conversationSyncState{Status: "failed", Error: "应用正在停止，无法连接对话", UpdatedAt: time.Now().UTC()}
		m.states[key] = state
		m.mu.Unlock()
		return state
	}
	if !m.acceptSelectionLocked(accountID, chatID, clientID, selection) {
		state, ok := m.states[key]
		if !ok {
			state = conversationSyncState{Status: "idle", UpdatedAt: time.Now().UTC()}
		}
		m.mu.Unlock()
		return state
	}
	if pending, ok := m.pending[accountID]; ok && pending.key == key {
		current := m.states[key]
		m.mu.Unlock()
		return current
	}
	if active, ok := m.active[accountID]; ok {
		if active.key == key {
			if _, superseded := m.pending[accountID]; !superseded {
				current := m.states[key]
				m.mu.Unlock()
				return current
			}
		}
	}
	m.next++
	generation := m.next
	state := conversationSyncState{Status: "syncing", UpdatedAt: time.Now().UTC()}
	m.states[key] = state
	m.generations[key] = generation
	if active, ok := m.active[accountID]; ok {
		if previous, exists := m.pending[accountID]; exists && m.generations[previous.key] == previous.generation {
			m.states[previous.key] = conversationSyncState{Status: "idle", UpdatedAt: time.Now().UTC()}
		}
		m.pending[accountID] = conversationPendingSync{key: key, generation: generation}
		active.cancel()
	} else {
		m.launchLocked(key, generation)
	}
	m.mu.Unlock()
	return state
}

func (m *conversationSyncManager) acceptSelectionLocked(accountID string, chatID int64, clientID string, selection uint64) bool {
	if clientID == "" {
		return true
	}
	key := conversationClientKey{accountID: accountID, clientID: clientID}
	if current, ok := m.clients[key]; ok {
		if selection < current.sequence || selection == current.sequence && chatID != current.chatID {
			return false
		}
	} else if len(m.clients) >= 256 {
		var oldestKey conversationClientKey
		var oldest time.Time
		for candidate, value := range m.clients {
			if oldest.IsZero() || value.updatedAt.Before(oldest) {
				oldestKey, oldest = candidate, value.updatedAt
			}
		}
		delete(m.clients, oldestKey)
	}
	m.clients[key] = conversationClientSelection{sequence: selection, chatID: chatID, updatedAt: time.Now().UTC()}
	return true
}

func (m *conversationSyncManager) launchLocked(key conversationSyncKey, generation uint64) {
	jobCtx, cancel := context.WithCancel(m.ctx)
	m.active[key.accountID] = conversationActiveSync{key: key, generation: generation, cancel: cancel}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		indexed, err := m.telegram.SyncMedia(jobCtx, key.accountID, key.chatID)
		result := conversationSyncState{Status: "connected", Indexed: indexed, UpdatedAt: time.Now().UTC()}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				result.Status = "idle"
			} else {
				result.Status = "failed"
				result.Error = "对话连接失败，请确认 Telegram 登录状态和代理连接"
			}
		}
		m.mu.Lock()
		if m.generations[key] == generation {
			m.states[key] = result
		}
		if active, ok := m.active[key.accountID]; ok && active.generation == generation {
			delete(m.active, key.accountID)
			if pending, exists := m.pending[key.accountID]; exists {
				delete(m.pending, key.accountID)
				if !m.stopped && m.ctx.Err() == nil {
					m.launchLocked(pending.key, pending.generation)
				} else if m.generations[pending.key] == pending.generation {
					m.states[pending.key] = conversationSyncState{Status: "idle", UpdatedAt: time.Now().UTC()}
				}
			}
		}
		m.mu.Unlock()
	}()
}

func (m *conversationSyncManager) shutdown(ctx context.Context) error {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		m.cancel()
		for accountID, pending := range m.pending {
			if m.generations[pending.key] == pending.generation {
				m.states[pending.key] = conversationSyncState{Status: "idle", UpdatedAt: time.Now().UTC()}
			}
			delete(m.pending, accountID)
		}
	}
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *conversationSyncManager) status(accountID string, chatID int64) conversationSyncState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state, ok := m.states[conversationSyncKey{accountID: accountID, chatID: chatID}]; ok {
		return state
	}
	return conversationSyncState{Status: "idle", UpdatedAt: time.Now().UTC()}
}
