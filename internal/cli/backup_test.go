package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"configblender/internal/centralapi"
	"configblender/internal/cli"
	"configblender/internal/recipesource"
	"configblender/internal/userdb"
)

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// `backup --central-url` with an admin key writes a complete 0600 copy;
// a second run without --force refuses and leaves the first untouched.
func TestBackup_Remote_WritesFileAndRefusesOverwrite(t *testing.T) {
	url, keys, _ := newAuthTestServer(t)
	t.Setenv(cli.APIKeyEnv, keys[userdb.RoleAdmin])

	out := filepath.Join(t.TempDir(), "backup.db")
	n, err := cli.Backup(cli.Target{CentralURL: url}, out, false)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != n || info.Mode().Perm() != 0o600 {
		t.Errorf("backup file: size %d mode %o, want size %d mode 600", info.Size(), info.Mode().Perm(), n)
	}
	sum, err := cli.CheckBackup(out)
	if err != nil {
		t.Fatalf("CheckBackup: %v", err)
	}
	if sum.ServiceAccounts != 3 {
		t.Errorf("backup holds %d service accounts, want 3", sum.ServiceAccounts)
	}

	os.WriteFile(out, []byte("previous backup"), 0o600)
	if _, err := cli.Backup(cli.Target{CentralURL: url}, out, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("second Backup without --force: err = %v, want a refusal naming --force", err)
	}
	if b, _ := os.ReadFile(out); string(b) != "previous backup" {
		t.Error("a refused backup changed the existing file")
	}
	if _, err := cli.Backup(cli.Target{CentralURL: url}, out, true); err != nil {
		t.Fatalf("Backup --force: %v", err)
	}
	if _, err := cli.CheckBackup(out); err != nil {
		t.Errorf("CheckBackup after --force: %v", err)
	}
	if names := dirEntries(t, filepath.Dir(out)); len(names) != 1 {
		t.Errorf("directory holds %v, want only the backup", names)
	}
}

// A non-admin key is refused with 403; without a key the error says to
// set one. Neither leaves a file behind.
func TestBackup_Remote_NonAdminRefused(t *testing.T) {
	url, keys, _ := newAuthTestServer(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "backup.db")

	t.Setenv(cli.APIKeyEnv, keys[userdb.RoleRead])
	if _, err := cli.Backup(cli.Target{CentralURL: url}, out, false); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("Backup with a read key: err = %v, want a 403", err)
	}
	t.Setenv(cli.APIKeyEnv, "")
	if _, err := cli.Backup(cli.Target{CentralURL: url}, out, false); err == nil || !strings.Contains(err.Error(), cli.APIKeyEnv) {
		t.Errorf("Backup without a key: err = %v, want it to name %s", err, cli.APIKeyEnv)
	}
	if names := dirEntries(t, dir); len(names) != 0 {
		t.Errorf("refused backups left %v behind", names)
	}
}

// A download cut short — fewer bytes than the announced Content-Length —
// fails and leaves neither the final file nor a temporary one.
func TestBackup_Remote_InterruptedDownloadLeavesNoFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != centralapi.BackupPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", "1048576")
		w.WriteHeader(http.StatusOK)
		w.Write(make([]byte, 4096))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // drop the connection mid-body
	}))
	defer srv.Close()
	t.Setenv(cli.APIKeyEnv, "cbk_whatever")

	dir := t.TempDir()
	out := filepath.Join(dir, "backup.db")
	if _, err := cli.Backup(cli.Target{CentralURL: srv.URL}, out, false); err == nil {
		t.Fatal("Backup of a cut download: want an error")
	}
	if names := dirEntries(t, dir); len(names) != 0 {
		t.Errorf("an interrupted download left %v behind", names)
	}
}

// `backup --db` copies a local database no server has open.
func TestBackup_Local(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "recipes.db")
	store, err := recipesource.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()

	out := filepath.Join(dir, "backup.db")
	if _, err := cli.Backup(cli.Target{DB: dbPath}, out, false); err != nil {
		t.Fatalf("Backup --db: %v", err)
	}
	if _, err := cli.CheckBackup(out); err != nil {
		t.Errorf("CheckBackup: %v", err)
	}
	if _, err := cli.Backup(cli.Target{DB: dbPath, CentralURL: "http://x"}, filepath.Join(dir, "b2.db"), false); err == nil {
		t.Error("Backup with both --db and --central-url: want an error")
	}
}
