package tgclient

import (
	"context"
	"errors"
	"github.com/9904099/teldeck/internal/account"
	"github.com/gotd/td/tgerr"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func supervisorService(t *testing.T, attempt func(*runner) error) (*Service, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	store := account.NewStore(filepath.Join(dir, "accounts"))
	if err := store.Save(account.Credentials{ID: "a", APIID: 1, APIHash: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := NewService(ctx, store, nil, dir)
	s.attempt = attempt
	t.Cleanup(cancel)
	return s, cancel
}

func waitAttempt(t *testing.T, ch <-chan *runner) *runner {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(4 * time.Second):
		t.Fatal("no background replacement without HTTP/tasks")
		return nil
	}
}

func TestSupervisorRecoversWithoutHTTPOrTasks(t *testing.T) {
	for _, failure := range []error{errors.New("transient"), context.Canceled, nil} {
		t.Run(fmtFailure(failure), func(t *testing.T) {
			attempts := make(chan *runner, 10)
			var count atomic.Int32
			s, cancel := supervisorService(t, func(r *runner) error {
				attempts <- r
				if count.Add(1) == 1 {
					return failure
				}
				r.setAuthorized(nil)
				r.readyOnce.Do(func() { close(r.ready) })
				<-r.clientCtx.Done()
				return r.clientCtx.Err()
			})
			// Start once; no HTTP server, scheduler, Status polling or further Start.
			ctx, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			if _, err := s.Start(ctx, "a"); err != nil {
				t.Fatal(err)
			}
			old := waitAttempt(t, attempts)
			replacement := waitAttempt(t, attempts)
			if old == replacement || !old.exited() {
				t.Fatal("overlapping owner")
			}
			cancel()
			select {
			case <-replacement.done:
			case <-time.After(time.Second):
				t.Fatal("runner leaked")
			}
		})
	}
}
func fmtFailure(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

func TestSupervisorPermanentAuthorizationDoesNotRebuild(t *testing.T) {
	attempts := make(chan *runner, 10)
	s, _ := supervisorService(t, func(r *runner) error { attempts <- r; return &tgerr.Error{Code: 401, Type: "AUTH_KEY_UNREGISTERED"} })
	if _, err := s.Start(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	r := waitAttempt(t, attempts)
	<-r.done
	// Even queue resolution must not override terminal authorization policy.
	_, _ = s.authorized(context.Background(), "a")
	select {
	case <-attempts:
		t.Fatal("permanent authorization recreated")
	case <-time.After(1200 * time.Millisecond):
	}
	if s.Status("a").Status != "auth_required" {
		t.Fatal("permanent state missing")
	}
}

func TestSupervisorStartRequestCancellationDoesNotOwnRunner(t *testing.T) {
	attempts := make(chan *runner, 10)
	s, cancel := supervisorService(t, func(r *runner) error { attempts <- r; <-r.clientCtx.Done(); return r.clientCtx.Err() })
	ctx, stop := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := s.Start(ctx, "a"); result <- err }()
	r := waitAttempt(t, attempts)
	stop()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if r.clientCtx.Err() != nil {
		t.Fatal("request canceled service runner")
	}
	cancel()
	select {
	case <-r.done:
	case <-time.After(time.Second):
		t.Fatal("runner leaked")
	}
}

func TestSupervisorLifecycleWinsRecovery(t *testing.T) {
	for _, action := range []string{"disconnect", "switch", "logout", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			attempts := make(chan *runner, 16)
			fail := make(chan struct{})
			var active atomic.Int32
			var overlap atomic.Bool
			s, cancel := supervisorService(t, func(r *runner) error {
				if active.Add(1) != 1 {
					overlap.Store(true)
				}
				defer active.Add(-1)
				attempts <- r
				r.setAuthorized(nil)
				r.readyOnce.Do(func() { close(r.ready) })
				select {
				case <-fail:
					return context.Canceled
				case <-r.clientCtx.Done():
					return r.clientCtx.Err()
				}
			})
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
			if _, err = s.Start(context.Background(), "a"); err != nil {
				t.Fatal(err)
			}
			old := waitAttempt(t, attempts)
			// Hold lifecycle lock while transport failure completes and recovery queues.
			s.appMu.Lock()
			close(fail)
			<-old.done
			// Simultaneous queue requests cannot replace this owner before retryAfter.
			result := make(chan struct{})
			go func() { _, _ = s.authorized(context.Background(), "a"); close(result) }()
			s.appMu.Unlock()
			ctx, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			switch action {
			case "disconnect":
				_, err = s.DisconnectApplicationProxy(ctx, p.ID)
			case "switch":
				_, err = s.ConnectApplicationProxy(ctx, q.ID)
			case "logout":
				err = s.Logout(ctx, "a")
			case "shutdown":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			<-result
			select {
			case <-old.supervisedDone:
			case <-time.After(time.Second):
				t.Fatal("old supervisor leaked")
			}
			if action == "switch" {
				replacement := waitAttempt(t, attempts)
				if replacement == old || replacement.credentials.ActiveProxyID != q.ID {
					t.Fatal("stale generation/route revived")
				}
				cancel()
				<-replacement.done
				<-replacement.supervisedDone
			} else {
				select {
				case <-attempts:
					t.Fatal("manual lifecycle resurrected")
				case <-time.After(1100 * time.Millisecond):
				}
			}
			if overlap.Load() {
				t.Fatal("parallel session owners")
			}
			if action == "shutdown" {
				if _, err := s.Start(context.Background(), "a"); err == nil {
					t.Fatal("Start resurrected stopped service")
				}
			}
		})
	}
}

func TestSupervisorOnDeadDoesNotBlockOrReplaceLiveRun(t *testing.T) {
	attempts := make(chan *runner, 10)
	s, cancel := supervisorService(t, func(r *runner) error {
		attempts <- r
		r.readyOnce.Do(func() { close(r.ready) })
		<-r.clientCtx.Done()
		return r.clientCtx.Err()
	})
	if _, err := s.Start(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	r := waitAttempt(t, attempts)
	r.mu.Lock()
	returned := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			r.onDead(errors.New("secret"))
		}
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("OnDead blocked")
	}
	r.mu.Unlock()
	select {
	case <-attempts:
		t.Fatal("live Run replaced")
	case <-time.After(1100 * time.Millisecond):
	}
	cancel()
	<-r.done
	<-r.supervisedDone
}

func TestSupervisorBackoffBoundedAndContinues(t *testing.T) {
	delay := time.Duration(0)
	for i := 0; i < 100; i++ {
		next := retryDelay(delay)
		if next < time.Second || next > 30*time.Second || next < delay {
			t.Fatal("unbounded/backwards retry")
		}
		delay = next
	}
	if delay != 30*time.Second {
		t.Fatal("wrong cap")
	}
	attempts := make(chan *runner, 10)
	s, cancel := supervisorService(t, func(r *runner) error { attempts <- r; return errors.New("transient") })
	if _, err := s.Start(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	first := waitAttempt(t, attempts)
	second := waitAttempt(t, attempts)
	third := waitAttempt(t, attempts)
	if !(first.generation < second.generation && second.generation < third.generation) {
		t.Fatal("generation did not advance")
	}
	cancel()
	<-third.done
	<-third.supervisedDone
}

func TestSupervisorPermanentGateSurvivesLateStateUpdate(t *testing.T) {
	attempts := make(chan *runner, 10)
	s, _ := supervisorService(t, func(r *runner) error { attempts <- r; return &tgerr.Error{Code: 401, Type: "SESSION_REVOKED"} })
	_, _ = s.Start(context.Background(), "a")
	r := waitAttempt(t, attempts)
	<-r.done
	// A canceled login worker can finish after Run. UI state is not retry policy.
	r.setState(func(st *State) { st.Status = "error" })
	if s.Status("a").Status != "auth_required" {
		t.Fatal("late state hid terminal authorization failure")
	}
	_, _ = s.authorized(context.Background(), "a")
	select {
	case <-attempts:
		t.Fatal("late state update bypassed permanent failure")
	case <-time.After(1100 * time.Millisecond):
	}
}

func TestSupervisorDiagnosticsNeverEchoError(t *testing.T) {
	for _, err := range []error{errors.New("dial socks5://user:secret@host:42 account media session"), context.Canceled} {
		got := sanitizeError(err)
		if strings.Contains(got, "secret") || got == err.Error() {
			t.Fatalf("unsafe/noncategorical diagnostic: %q", got)
		}
	}
}
