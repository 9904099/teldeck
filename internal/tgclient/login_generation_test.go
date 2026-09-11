package tgclient

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Interleave a lifecycle change exactly when Start begins its unlocked ready wait.
type loginInterleaveContext struct {
	context.Context
	once   sync.Once
	change func()
}

func (c *loginInterleaveContext) Done() <-chan struct{} { c.once.Do(c.change); return c.Context.Done() }

func TestLoginRejectsLifecycleChangeAfterStart(t *testing.T) {
	for _, login := range []string{"qr", "phone"} {
		for _, action := range []string{"logout", "replacement"} {
			t.Run(login+"/"+action, func(t *testing.T) {
				defer func() {
					if v := recover(); v != nil {
						t.Errorf("login panicked after lifecycle change: %v", v)
					}
				}()
				s, _ := supervisorService(t, nil)
				runCtx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r := &runner{ready: make(chan struct{}), done: make(chan struct{}), suppressDone: make(chan struct{}), runCtx: runCtx, clientCtx: runCtx, qrRunning: true, state: State{Status: "awaiting_qr"}}
				var stopped sync.Once
				r.cancel = func() { cancel(); stopped.Do(func() { close(r.done) }) }
				s.runners["a"] = r
				deadline, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				ctx := &loginInterleaveContext{Context: deadline, change: func() {
					if action == "logout" {
						if err := s.Logout(deadline, "a"); err != nil {
							t.Error(err)
						}
					} else {
						s.appMu.Lock()
						s.mu.Lock()
						r.cancel()
						s.runners["a"] = &runner{ready: make(chan struct{}), done: make(chan struct{}), qrRunning: true, state: State{Status: "connecting"}}
						s.mu.Unlock()
						s.appMu.Unlock()
					}
					close(r.ready)
				}}
				var err error
				if login == "qr" {
					_, err = s.StartQR(ctx, "a")
				} else {
					_, err = s.StartPhone(ctx, "a", "+12025550123")
				}
				if err == nil {
					t.Fatal("login accepted unready replacement generation")
				}
			})
		}
	}
}
