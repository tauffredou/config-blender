package centralserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"configblender/internal/recipesource"
)

// newScheduledServer builds a Server with automatic backups into dir and a
// clock that advances one minute per backup, so several backups never
// share a file name.
func newScheduledServer(t *testing.T, dir string, interval time.Duration, keep int) *Server {
	t.Helper()
	store, err := recipesource.Open(filepath.Join(t.TempDir(), "recipes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	s := New(store, WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), WithScheduledBackups(BackupSchedule{Dir: dir, Interval: interval, Keep: keep}))
	var mu sync.Mutex
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	s.backups.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Minute)
		return clock
	}
	return s
}

func backupFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "configblender-") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

func metricsBody(t *testing.T, s *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

// Each scheduled backup is a complete 0600 database; after each one only
// the newest Keep backups remain, and other files in the directory are
// never touched. Both metrics follow.
func TestScheduledBackup_RotationAndMetrics(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "operator-notes.txt"), []byte("keep me"), 0o644)
	os.WriteFile(filepath.Join(dir, "configblender-manual.db"), []byte("keep me too"), 0o600)
	s := newScheduledServer(t, dir, time.Hour, 2)

	if body := metricsBody(t, s); !strings.Contains(body, "configblender_backup_last_success_timestamp_seconds 0") || !strings.Contains(body, "configblender_backup_failures_total 0") {
		t.Errorf("metrics before any backup:\n%s", body)
	}

	for range 4 {
		s.runScheduledBackup(context.Background())
	}
	got := backupFiles(t, dir)
	want := []string{"configblender-20261204T100300Z.db", "configblender-20261204T100400Z.db", "configblender-manual.db"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("backups after 4 runs with keep=2: %v, want %v", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "operator-notes.txt")); string(b) != "keep me" {
		t.Error("an unrelated file was touched")
	}
	for _, name := range want[:2] {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, info.Mode().Perm())
		}
		if _, err := recipesource.CheckBackup(p); err != nil {
			t.Errorf("CheckBackup(%s): %v", name, err)
		}
	}
	// Last success: the newest backup's time.
	wantTS := time.Date(2026, 12, 4, 10, 4, 0, 0, time.UTC).Unix()
	if body := metricsBody(t, s); !strings.Contains(body, "configblender_backup_last_success_timestamp_seconds "+strconv.FormatFloat(float64(wantTS), 'g', -1, 64)+"\n") || !strings.Contains(body, "configblender_backup_failures_total 0") {
		t.Errorf("metrics after 4 successes (want last success %d):\n%s", wantTS, body)
	}

	// The directory disappears: the backup fails, is counted, and nothing
	// else happens — the next run tries again.
	os.RemoveAll(dir)
	s.runScheduledBackup(context.Background())
	if body := metricsBody(t, s); !strings.Contains(body, "configblender_backup_failures_total 1") {
		t.Errorf("metrics after a failure:\n%s", body)
	}
}

// RunScheduledBackups takes a backup every interval until its context ends.
func TestRunScheduledBackups_TicksUntilCancelled(t *testing.T) {
	dir := t.TempDir()
	s := newScheduledServer(t, dir, 20*time.Millisecond, 10)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.RunScheduledBackups(ctx); close(done) }()

	deadline := time.Now().Add(5 * time.Second)
	for len(backupFiles(t, dir)) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("only %v after 5s of a 20ms schedule", backupFiles(t, dir))
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunScheduledBackups did not return after its context was cancelled")
	}
}
