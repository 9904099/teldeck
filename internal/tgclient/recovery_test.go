package tgclient

import (
	"context"
	"errors"
	"github.com/9904099/teldeck/internal/queue"
	"sync"
	"testing"
	"time"
)

func TestRecoveryWaitsForAuthorizationWithCallerContext(t *testing.T) {
	s, proxyID := restartWithDisconnectedPolicy(t)
	if _, err := s.ConnectApplicationProxy(context.Background(), proxyID); err != nil {
		t.Fatal(err)
	}
	r := &runner{ready: make(chan struct{}), done: make(chan struct{}), cancel: func() {}, state: State{Status: "connecting"}}
	s.runners["a"] = r
	t.Cleanup(func() { close(r.done) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := s.Resolve(ctx, queue.Task{AccountID: "a"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connecting runner consumed retry before caller deadline: %v", err)
	}
}

type recoveryCheckedContext struct {
	context.Context
	checked chan struct{}
	once    sync.Once
}

func (c *recoveryCheckedContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

func TestRecoveryCanceledWhileWaitingForLifecycleLockDoesNotStart(t *testing.T) {
	s, proxyID := restartWithDisconnectedPolicy(t)
	if _, err := s.ConnectApplicationProxy(context.Background(), proxyID); err != nil {
		t.Fatal(err)
	}
	old := &runner{done: make(chan struct{}), cancel: func() {}}
	close(old.done)
	s.runners["a"] = old
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &recoveryCheckedContext{Context: parent, checked: make(chan struct{})}
	s.appMu.Lock()
	result := make(chan error, 1)
	go func() { _, err := s.authorized(ctx, "a"); result <- err }()
	<-ctx.checked
	cancel()
	s.appMu.Unlock()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.mu.Lock()
	got := s.runners["a"]
	s.mu.Unlock()
	if got != old {
		t.Fatal("canceled authorization started a replacement runner")
	}
}

type recoveryWaitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *recoveryWaitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestRecoveryAuthorizationWaitAllowsLifecycleChanges(t *testing.T) {
	for _, action := range []string{"authorized", "disconnect", "replacement"} {
		t.Run(action, func(t *testing.T) {
			s, proxyID := restartWithDisconnectedPolicy(t)
			if _, err := s.ConnectApplicationProxy(context.Background(), proxyID); err != nil {
				t.Fatal(err)
			}
			r := &runner{ready: make(chan struct{}), done: make(chan struct{}), state: State{Status: "connecting"}}
			var stopped sync.Once
			r.cancel = func() { stopped.Do(func() { close(r.done) }) }
			t.Cleanup(r.cancel)
			s.runners["a"] = r
			deadline, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			ctx := &recoveryWaitingContext{Context: deadline, waiting: make(chan struct{})}
			result := make(chan error, 1)
			go func() {
				got, err := s.authorized(ctx, "a")
				if err == nil && got != r {
					err = errors.New("wrong runner")
				}
				result <- err
			}()
			select {
			case <-ctx.waiting:
			case <-deadline.Done():
				t.Fatal("never entered authorization wait")
			}
			switch action {
			case "authorized":
				r.setAuthorized(nil)
				close(r.ready)
			case "disconnect":
				if _, err := s.DisconnectApplicationProxy(deadline, proxyID); err != nil {
					t.Fatal("wait blocked disconnect", err)
				}
			case "replacement":
				// A route switch can complete while the old authorization waiter wakes.
				s.appMu.Lock()
				s.mu.Lock()
				delete(s.runners, "a")
				s.mu.Unlock()
				r.setAuthorized(nil)
				close(r.ready)
				s.appMu.Unlock()
			}
			select {
			case err := <-result:
				if (err == nil) != (action == "authorized") {
					t.Fatalf("action=%s err=%v", action, err)
				}
			case <-deadline.Done():
				t.Fatal("authorization waiter stuck")
			}
		})
	}
}

func TestRecoveryReplacesOnlyExitedRunner(t *testing.T) {
	for _, mode := range []string{"live", "stopping", "exited"} {
		t.Run(mode, func(t *testing.T) {
			exited := mode == "exited"
			s, proxyID := restartWithDisconnectedPolicy(t)
			if _, err := s.ConnectApplicationProxy(context.Background(), proxyID); err != nil {
				t.Fatal(err)
			}
			oldCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			old := &runner{done: make(chan struct{}), ready: make(chan struct{}), cancel: cancel, clientCtx: oldCtx, state: State{Status: "authorized"}}
			close(old.ready)
			if mode == "stopping" {
				cancel()
			}
			if exited {
				cancel()
				close(old.done)
			} else {
				t.Cleanup(func() { close(old.done) })
			}
			s.runners["a"] = old
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
					defer cancel()
					_, _ = s.authorized(ctx, "a")
				}()
			}
			wg.Wait()
			s.mu.Lock()
			got := s.runners["a"]
			s.mu.Unlock()
			if exited && got == old {
				t.Fatal("download resolution retained exited runner")
			}
			if !exited && got != old {
				t.Fatal("live runner replaced during internal reconnection")
			}
			if exited {
				unlock := s.lockAccount("a")
				again, err := s.startRunner("a")
				unlock()
				if err != nil || again != got {
					t.Fatal("recovery created multiple session owners", err)
				}
			}
		})
	}
}

func TestRecoveryStartReplacesExitedRunner(t *testing.T) {
	s, proxyID := restartWithDisconnectedPolicy(t)
	if _, err := s.ConnectApplicationProxy(context.Background(), proxyID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)
	old := &runner{done: done, cancel: func() {}}
	s.runners["a"] = old
	unlock := s.lockAccount("a")
	got, err := s.startRunner("a")
	unlock()
	if err != nil || got == old {
		t.Fatal("start retained exited runner", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock = s.lockAccount("a")
	err = s.stopRunner(ctx, "a")
	unlock()
	if err != nil {
		t.Fatal(err)
	}
}
