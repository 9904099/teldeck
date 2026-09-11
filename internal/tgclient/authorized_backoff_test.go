package tgclient

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuthorizedBackoffWaitsForDeadlineOrNextReady(t *testing.T) {
	for _, recover := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "ready"}[recover], func(t *testing.T) {
			attempts := make(chan *runner, 10)
			var count atomic.Int32
			s, cancel := supervisorService(t, func(r *runner) error {
				attempts <- r
				if count.Add(1) <= 2 {
					return errors.New("transient")
				}
				r.setAuthorized(nil)
				r.readyOnce.Do(func() { close(r.ready) })
				<-r.clientCtx.Done()
				return r.clientCtx.Err()
			})
			defer cancel()
			_, err := s.Start(context.Background(), "a")
			if err != nil {
				t.Fatal(err)
			}
			waitAttempt(t, attempts)
			second := waitAttempt(t, attempts)
			<-second.done
			if second.retryDelay < 2*time.Second {
				t.Fatal("consecutive failure did not increase backoff")
			}
			budget := 100 * time.Millisecond
			if recover {
				budget = 4 * time.Second
			}
			ctx, stop := context.WithTimeout(context.Background(), budget)
			defer stop()
			got, err := s.authorized(ctx, "a")
			if recover {
				if err != nil || got == second || got == nil {
					t.Fatalf("did not wait for next ready generation: %v", err)
				}
				if got.clientCtx.Err() != nil {
					t.Fatal("caller canceled live Run")
				}
			} else if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("backoff consumed task retry before caller deadline: %v", err)
			}
		})
	}
}

func TestAuthorizedBackoffLifecycleInterruptsWait(t *testing.T) {
	for _, action := range []string{"disconnect", "logout", "switch", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			attempts := make(chan *runner, 10)
			s, cancel := supervisorService(t, func(r *runner) error { attempts <- r; return errors.New("transient") })
			p, err := s.AddApplicationProxy("first", "socks5://127.0.0.1:1")
			if err != nil {
				t.Fatal(err)
			}
			q, err := s.AddApplicationProxy("second", "socks5://127.0.0.1:2")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.ConnectApplicationProxy(context.Background(), p.ID); err != nil {
				t.Fatal(err)
			}
			_, _ = s.Start(context.Background(), "a")
			r := waitAttempt(t, attempts)
			<-r.done
			deadline, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			ctx := &recoveryWaitingContext{Context: deadline, waiting: make(chan struct{})}
			result := make(chan error, 1)
			go func() { _, err := s.authorized(ctx, "a"); result <- err }()
			select {
			case <-ctx.waiting:
			case err := <-result:
				t.Fatalf("returned before wait: %v", err)
			case <-deadline.Done():
				t.Fatal("no wait")
			}
			switch action {
			case "disconnect":
				_, err = s.DisconnectApplicationProxy(deadline, p.ID)
			case "logout":
				err = s.Logout(deadline, "a")
			case "switch":
				_, err = s.ConnectApplicationProxy(deadline, q.ID)
			case "shutdown":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("lifecycle ignored")
				}
			case <-time.After(300 * time.Millisecond):
				t.Fatal("lifecycle did not interrupt backoff")
			}
		})
	}
}
