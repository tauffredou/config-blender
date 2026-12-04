package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --backup-dir is optional; when set, the server refuses to start unless
// the directory exists and is writable and the interval and keep count are
// in range.
func TestBackupSchedule(t *testing.T) {
	if cfg, err := backupSchedule("", time.Second, 0); cfg != nil || err != nil {
		t.Errorf("no --backup-dir: got %+v, %v, want disabled (other flags ignored)", cfg, err)
	}

	dir := t.TempDir()
	cfg, err := backupSchedule(dir, 24*time.Hour, 7)
	if err != nil || cfg == nil || cfg.Dir != dir || cfg.Interval != 24*time.Hour || cfg.Keep != 7 {
		t.Errorf("valid flags: got %+v, %v", cfg, err)
	}

	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	cases := map[string]struct {
		dir      string
		interval time.Duration
		keep     int
		want     string
	}{
		"missing dir":    {filepath.Join(dir, "missing"), time.Hour, 1, "no such file or directory"},
		"a file":         {file, time.Hour, 1, "not a directory"},
		"short interval": {dir, 59 * time.Second, 1, "--backup-interval"},
		"keep zero":      {dir, time.Hour, 0, "--backup-keep"},
	}
	if os.Geteuid() != 0 {
		ro := t.TempDir()
		os.Chmod(ro, 0o500)
		t.Cleanup(func() { os.Chmod(ro, 0o700) })
		cases["read-only dir"] = struct {
			dir      string
			interval time.Duration
			keep     int
			want     string
		}{ro, time.Hour, 1, "not writable"}
	}
	for name, c := range cases {
		cfg, err := backupSchedule(c.dir, c.interval, c.keep)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %+v, %v, want an error containing %q", name, cfg, err, c.want)
		}
	}
	if _, err := backupSchedule(dir, time.Minute, 1); err != nil {
		t.Errorf("the minimum interval and keep: %v", err)
	}
}
