package centralserver_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"configblender/internal/centralapi"
	"configblender/internal/centralserver"
	"configblender/internal/gitsourcedb"
	"configblender/internal/recipesource"
	"configblender/internal/userdb"
)

// syncBuffer is a bytes.Buffer safe for the server's concurrent log writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const sourceSecret = "ghp_backup-test-secret"

// newBackupTestServer is newTestServer with a captured log and a Git
// source holding credentials, so a test can check the secret never reaches
// the log.
func newBackupTestServer(t *testing.T) (*httptest.Server, *syncBuffer) {
	t.Helper()
	store, err := recipesource.Open(filepath.Join(t.TempDir(), "recipes.db"), recipesource.WithPasswordHashCost(bcrypt.MinCost))
	if err != nil {
		t.Fatalf("recipesource.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	if err := store.CreateUser(ctx, testAdminUser, testAdminPassword, userdb.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSource(ctx, "private", &gitsourcedb.GitSource{Repo: "https://example.com/private.git", Auth: &gitsourcedb.Credentials{Username: "bot", Password: sourceSecret}}); err != nil {
		t.Fatal(err)
	}

	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	srv := httptest.NewServer(centralserver.New(store, centralserver.WithLogger(log)).Handler())
	t.Cleanup(srv.Close)
	return srv, logs
}

var backupFilenameRE = regexp.MustCompile(`^attachment; filename="configblender-\d{8}T\d{6}Z\.db"$`)

// An admin — by session cookie or by service-account key — gets the whole
// database as a download that opens as a complete configblender database.
func TestBackup_AdminGetsCompleteCopy(t *testing.T) {
	srv, logs := newBackupTestServer(t)
	adminKey := createServiceAccount(t, srv, "backup-bot", "admin")

	sessionReq, _ := http.NewRequest(http.MethodGet, srv.URL+centralapi.BackupPath, nil)
	sessionResp, err := adminSession(t, srv).Do(sessionReq)
	if err != nil {
		t.Fatal(err)
	}
	for name, resp := range map[string]*http.Response{
		"session":     sessionResp,
		"service key": bearerRequest(t, http.MethodGet, srv.URL+centralapi.BackupPath, adminKey, nil),
	} {
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("%s: reading body: %v", name, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200: %s", name, resp.StatusCode, body)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("%s: Content-Type = %q", name, ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); !backupFilenameRE.MatchString(cd) {
			t.Errorf("%s: Content-Disposition = %q, want %s", name, cd, backupFilenameRE)
		}
		if cl, _ := strconv.Atoi(resp.Header.Get("Content-Length")); cl != len(body) || cl == 0 {
			t.Errorf("%s: Content-Length = %d, body = %d bytes", name, cl, len(body))
		}

		path := filepath.Join(t.TempDir(), "backup.db")
		os.WriteFile(path, body, 0o600)
		sum, err := recipesource.CheckBackup(path)
		if err != nil {
			t.Fatalf("%s: CheckBackup: %v", name, err)
		}
		if sum.Sources != 1 || sum.HumanAccounts != 1 || sum.ServiceAccounts != 1 || !sum.SessionKey {
			t.Errorf("%s: backup summary = %+v, want the source, both accounts and the session key", name, *sum)
		}
	}

	log := logs.String()
	for _, who := range []string{testAdminUser, "backup-bot"} {
		if !strings.Contains(log, `"msg":"database backup taken","username":"`+who+`"`) {
			t.Errorf("log has no backup line naming %s:\n%s", who, log)
		}
	}
	if !strings.Contains(log, `"bytes":`) || !strings.Contains(log, `"duration_ms":`) {
		t.Errorf("backup log line lacks size or duration:\n%s", log)
	}
	if strings.Contains(log, sourceSecret) {
		t.Error("the log contains the Git source's secret")
	}
}

// Every role but admin is refused — by session or service key — and an
// anonymous caller gets 401; none of them receives any database byte.
func TestBackup_NonAdminForbidden_AnonymousUnauthorized(t *testing.T) {
	srv, _ := newBackupTestServer(t)

	for _, role := range []userdb.Role{userdb.RoleSourceManager, userdb.RoleContributor, userdb.RoleRead} {
		key := createServiceAccount(t, srv, "svc-"+string(role), string(role))
		resp := bearerRequest(t, http.MethodGet, srv.URL+centralapi.BackupPath, key, nil)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("service account %s: status = %d, want 403", role, resp.StatusCode)
		}
		if bytes.Contains(body, []byte(sourceSecret)) {
			t.Errorf("service account %s: the refusal carries database content", role)
		}

		client := clientWithCookies(t, srv)
		loginAsUser(t, srv, client, "human-"+string(role), "password-"+string(role), string(role))
		if status, _ := get(t, client, srv.URL+centralapi.BackupPath, nil); status != http.StatusForbidden {
			t.Errorf("human %s: status = %d, want 403", role, status)
		}
	}

	if status, body := get(t, http.DefaultClient, srv.URL+centralapi.BackupPath, nil); status != http.StatusUnauthorized || strings.Contains(body, sourceSecret) {
		t.Errorf("anonymous: status = %d, want 401", status)
	}
	if status, _ := get(t, http.DefaultClient, srv.URL+centralapi.BackupPath, http.Header{"Authorization": {"Bearer cbk_not-a-key"}}); status != http.StatusUnauthorized {
		t.Errorf("unknown key: status = %d, want 401", status)
	}
}

// Without --backup-dir the automatic-backup metrics are not registered.
func TestBackupMetrics_AbsentWhenDisabled(t *testing.T) {
	srv, _ := newBackupTestServer(t)
	_, body := get(t, http.DefaultClient, srv.URL+"/metrics", nil)
	if strings.Contains(body, "configblender_backup_") {
		t.Errorf("/metrics exposes backup metrics with automatic backup disabled:\n%s", body)
	}
}
