package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/queue"
)

type diagnosticSource struct {
	err error
	n   int
}

func (diagnosticSource) Identity() string                          { return "synthetic-file" }
func (diagnosticSource) Size() int64                               { return 2 }
func (s diagnosticSource) ReadAt(p []byte, off int64) (int, error) { p[0] = 'x'; return s.n, s.err }

func TestNetworkProbeSafeDiagnostics(t *testing.T) {
	secret := "socks5://fixture-user:fixture-password@invalid/private/path"
	for _, tc := range []struct {
		name, stage, code string
		err               error
		n                 int
	}{
		{"resolve_unknown", "resolve", "source_probe_failed:resolve", errors.New(secret), 0},
		{"catalog_missing", "resolve", "source_probe_catalog_missing:resolve", fmt.Errorf("%s: %w", secret, sql.ErrNoRows), 0},
		{"resolve_permission", "resolve", "source_probe_storage_failed:resolve", fmt.Errorf("%s: %w", secret, os.ErrPermission), 0},
		{"resolve_disk_full", "resolve", "source_probe_storage_failed:resolve", syscall.ENOSPC, 0},
		{"bind_database", "bind", "source_probe_failed:bind", nil, 0},
		{"stat_path", "stat", "source_probe_storage_failed:stat", nil, 0},
		{"read_unknown", "read", "source_probe_read_failed:read", errors.New(secret), 0},
		{"read_short", "read", "source_probe_read_failed:read", nil, 0},
		{"read_eof", "read", "source_probe_read_failed:read", io.EOF, 0},
		{"read_permission", "read", "source_probe_storage_failed:read", &os.PathError{Op: "read", Path: secret, Err: syscall.EACCES}, 0},
		{"read_disk_io", "read", "source_probe_storage_failed:read", syscall.EIO, 0},
		{"network_resolve", "resolve", "network_unavailable", &queue.NetworkError{Cause: errors.New(secret)}, 0},
		{"network_read", "read", "network_unavailable", syscall.ECONNRESET, 0},
		{"identity_changed", "resolve", "source_changed", queue.ErrSourceChanged, 0},
		{"one_byte_eof", "read", "", io.EOF, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			path := filepath.Join(dir, "queue.db")
			q, err := queue.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			temp := filepath.Join(dir, "missing.part")
			if tc.stage == "stat" {
				if err = os.WriteFile(temp, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				temp = filepath.Join(temp, "child")
			}
			if err = q.Add(ctx, queue.Task{ID: "candidate", AccountID: "account", Status: queue.StatusRunning, ExpectedSize: 2, TempPath: temp}); err != nil {
				t.Fatal(err)
			}
			if err = q.WaitNetwork(ctx, "candidate", 0, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			if tc.stage == "bind" {
				db, e := sql.Open("sqlite", path)
				if e != nil {
					t.Fatal(e)
				}
				defer db.Close()
				if _, e = db.Exec(`CREATE TRIGGER synthetic_bind_failure BEFORE INSERT ON download_source_identity BEGIN SELECT RAISE(ABORT, 'fixture-password/private/path'); END;`); e != nil {
					t.Fatal(e)
				}
			}
			s := New(q, probeResolverFunc(func(context.Context, queue.Task) (downloader.Source, error) {
				if tc.stage == "resolve" {
					return nil, tc.err
				}
				return diagnosticSource{tc.err, tc.n}, nil
			}), Options{})
			circuits, err := q.DueNetwork(ctx, time.Now())
			if err != nil || len(circuits) != 1 {
				t.Fatalf("circuits %v %v", circuits, err)
			}
			s.probeNetwork(ctx, circuits[0])
			got, err := q.Get(ctx, "candidate")
			if err != nil {
				t.Fatal(err)
			}
			want := queue.StatusFailed
			if tc.code == "network_unavailable" {
				want = queue.StatusNetworkWait
			}
			if tc.code == "source_changed" {
				want = queue.StatusBlockedSourceChanged
			}
			if tc.code == "" {
				want = queue.StatusQueued
			}
			if got.Status != want || got.LastError != tc.code {
				t.Fatalf("got %s %q; want %s %q", got.Status, got.LastError, want, tc.code)
			}
			if want == queue.StatusFailed || want == queue.StatusBlockedSourceChanged {
				due, e := q.DueNetwork(ctx, time.Now().Add(time.Hour))
				if e != nil || len(due) != 0 {
					t.Fatalf("terminal candidate automatically retried: %v %v", due, e)
				}
			}
		})
	}
}
