package centralserver

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"configblender/internal/recipesource"
)

// Backups of the whole database (docs/05-recipe-and-crd.md, "Backup and
// restore"): on demand through GET centralapi.BackupPath, and automatically
// on a schedule when cmd/server runs with --backup-dir.

// handleBackup streams a consistent copy of the database. Content-Length is
// the copy's exact size, so a client can tell a complete download from one
// cut short: if the copy fails midway, the handler returns having written
// fewer bytes than announced and net/http closes the connection instead of
// ending the response cleanly.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	name := recipesource.BackupFileName(start)
	started := false
	n, err := s.store.BackupSized(func(size int64) io.Writer {
		started = true
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return w
	})
	caller := callerOf(r.Context()).subject
	if err != nil {
		s.log.ErrorContext(r.Context(), "database backup failed", "username", caller, "bytes", n, "duration_ms", time.Since(start).Milliseconds(), "request_id", requestID(r.Context()), "error", err)
		if !started {
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	s.log.InfoContext(r.Context(), "database backup taken", "username", caller, "bytes", n, "duration_ms", time.Since(start).Milliseconds(), "request_id", requestID(r.Context()))
}

// BackupSchedule configures automatic backups (WithScheduledBackups).
type BackupSchedule struct {
	// Dir receives the backups, named recipesource.BackupFileName, mode
	// 0600. It must exist and be writable (recipesource.CheckBackupDir).
	Dir string
	// Interval between two backups; the first is taken one Interval after
	// RunScheduledBackups starts.
	Interval time.Duration
	// Keep is how many backups to keep in Dir: after each success, older
	// ones (files matching the backup name pattern only) are deleted.
	Keep int
}

type scheduledBackups struct {
	BackupSchedule
	metrics *backupMetrics
	// now names each backup; time.Now, replaced in tests to take several
	// backups within one second.
	now func() time.Time
}

type backupMetrics struct {
	lastSuccess prometheus.Gauge
	failures    prometheus.Counter
}

func newBackupMetrics(reg prometheus.Registerer) *backupMetrics {
	return &backupMetrics{
		lastSuccess: promauto.With(reg).NewGauge(prometheus.GaugeOpts{
			Name: "configblender_backup_last_success_timestamp_seconds",
			Help: "Unix time the last successful automatic database backup was taken at, the one its file is named after (0 until the first one).",
		}),
		failures: promauto.With(reg).NewCounter(prometheus.CounterOpts{
			Name: "configblender_backup_failures_total",
			Help: "Total automatic database backups that failed.",
		}),
	}
}

// WithScheduledBackups enables automatic backups, and registers their two
// metrics (configblender_backup_last_success_timestamp_seconds,
// configblender_backup_failures_total) — absent from /metrics otherwise.
// Backups only run while RunScheduledBackups does.
func WithScheduledBackups(cfg BackupSchedule) Option {
	return func(s *Server) { s.backups = &scheduledBackups{BackupSchedule: cfg, now: time.Now} }
}

// RunScheduledBackups takes a backup every Interval until ctx is done, then
// returns. A failed backup is logged and counted, never fatal: the next one
// is attempted at the next tick. A no-op without WithScheduledBackups.
func (s *Server) RunScheduledBackups(ctx context.Context) {
	if s.backups == nil {
		return
	}
	ticker := time.NewTicker(s.backups.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runScheduledBackup(ctx)
		}
	}
}

func (s *Server) runScheduledBackup(ctx context.Context) {
	cfg := s.backups
	start := time.Now()
	// The backup's time: its file name and, on success, the
	// last-success gauge — so the gauge names the newest file.
	stamp := cfg.now()
	path := filepath.Join(cfg.Dir, recipesource.BackupFileName(stamp))
	n, err := recipesource.WriteBackupFile(path, false, func(w io.Writer) (int64, error) {
		return s.store.BackupSized(func(int64) io.Writer { return w })
	})
	if err != nil {
		cfg.metrics.failures.Inc()
		s.log.ErrorContext(ctx, "scheduled database backup failed", "path", path, "duration_ms", time.Since(start).Milliseconds(), "error", err)
		return
	}
	cfg.metrics.lastSuccess.Set(float64(stamp.Unix()))
	s.log.InfoContext(ctx, "scheduled database backup taken", "path", path, "bytes", n, "duration_ms", time.Since(start).Milliseconds())

	deleted, err := recipesource.PruneBackups(cfg.Dir, cfg.Keep)
	for _, p := range deleted {
		s.log.InfoContext(ctx, "old database backup deleted", "path", p)
	}
	if err != nil {
		// The backup itself succeeded; a rotation failure is worth a log
		// line, not a failed-backup count.
		s.log.ErrorContext(ctx, "deleting old database backups failed", "dir", cfg.Dir, "error", err)
	}
}
