package recipesource_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"

	"configblender/internal/gitsourcedb"
	"configblender/internal/recipesource"
	"configblender/internal/userdb"
	"configblender/recipe"
)

func openStore(t *testing.T, path string) *recipesource.Store {
	t.Helper()
	store, err := recipesource.Open(path, recipesource.WithPasswordHashCost(bcrypt.MinCost))
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func backupTo(t *testing.T, store *recipesource.Store, path string) int64 {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n, err := store.Backup(f)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	return n
}

// A backup taken while writers commit concurrently is the state of one
// point in time: every Recipe it holds has its full, gap-free history,
// whose latest version is the Recipe's current content, and the Recipes
// one writer created form a prefix of its sequence.
func TestBackup_ConsistentUnderConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := openStore(t, filepath.Join(dir, "recipes.db"))

	const writers, perWriter = 4, 40
	var wg sync.WaitGroup
	var stop atomic.Bool
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter && !stop.Load(); i++ {
				name := fmt.Sprintf("w%d-r%03d", w, i)
				// Three versions each, version v has v (empty) layers.
				for v := 1; v <= 3; v++ {
					spec := &recipe.Spec{Layers: make([]recipe.LayerSpec, v)}
					if err := store.Put(ctx, name, spec, "test"); err != nil {
						t.Errorf("Put(%s): %v", name, err)
						return
					}
				}
			}
		}()
	}

	var backups []string
	for i := range 5 {
		p := filepath.Join(dir, fmt.Sprintf("backup-%d.db", i))
		backupTo(t, store, p)
		backups = append(backups, p)
		time.Sleep(5 * time.Millisecond)
	}
	stop.Store(true)
	wg.Wait()

	for _, p := range backups {
		copyStore := openStore(t, p)
		names, err := copyStore.List(ctx)
		if err != nil {
			t.Fatalf("%s: List: %v", p, err)
		}
		perWriterNames := map[string][]string{}
		for _, name := range names {
			versions, err := copyStore.ListVersions(ctx, name)
			if err != nil {
				t.Fatalf("%s: ListVersions(%s): %v", p, name, err)
			}
			for i, v := range versions {
				if v.Version != i+1 {
					t.Errorf("%s: %s has versions %v, want 1..n without gaps", p, name, versions)
				}
			}
			latest, err := copyStore.GetVersion(ctx, name, len(versions))
			if err != nil {
				t.Fatalf("%s: GetVersion(%s): %v", p, name, err)
			}
			current, err := copyStore.Get(ctx, name)
			if err != nil {
				t.Fatalf("%s: Get(%s): %v", p, name, err)
			}
			if len(latest.Layers) != len(versions) || len(current.Layers) != len(versions) {
				t.Errorf("%s: %s current has %d layers, latest of %d versions has %d: the Recipe and its history disagree", p, name, len(current.Layers), len(versions), len(latest.Layers))
			}
			w := strings.SplitN(name, "-", 2)[0]
			perWriterNames[w] = append(perWriterNames[w], name)
		}
		for w, got := range perWriterNames {
			sort.Strings(got)
			for i, name := range got {
				if want := fmt.Sprintf("%s-r%03d", w, i); name != want {
					t.Errorf("%s: writer %s's Recipes %v are not a prefix of its sequence", p, w, got)
					break
				}
			}
		}
	}
}

func TestWriteBackupFile_RefusesOverwriteWithoutForce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(path, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(w io.Writer) (int64, error) { n, err := w.Write([]byte("new")); return int64(n), err }

	if _, err := recipesource.WriteBackupFile(path, false, write); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("WriteBackupFile over an existing file: err = %v, want a refusal naming --force", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "precious" {
		t.Errorf("existing file = %q after a refused write, want it untouched", got)
	}

	if _, err := recipesource.WriteBackupFile(path, true, write); err != nil {
		t.Fatalf("WriteBackupFile with overwrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("file = %q after an overwrite, want %q", got, "new")
	}
	assertOnlyFiles(t, dir, "backup.db")
}

func TestWriteBackupFile_FailureLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "backup.db")
	_, err := recipesource.WriteBackupFile(path, false, func(w io.Writer) (int64, error) {
		w.Write([]byte("half a datab"))
		return 12, errors.New("connection reset")
	})
	if err == nil {
		t.Fatal("WriteBackupFile: want the write error")
	}
	assertOnlyFiles(t, dir)
}

func TestWriteBackupFile_Mode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := recipesource.WriteBackupFile(path, false, func(w io.Writer) (int64, error) { return 0, nil }); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("backup mode = %o, want 600", mode)
	}
}

func assertOnlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
		t.Errorf("files in %s = %v, want %v", dir, got, want)
	}
}

func TestPruneBackups_KeepsNewestAndNothingElseIsTouched(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var backups []string
	for i := range 5 {
		name := recipesource.BackupFileName(base.Add(time.Duration(i) * time.Hour))
		backups = append(backups, name)
		os.WriteFile(filepath.Join(dir, name), nil, 0o600)
	}
	others := []string{"notes.txt", "recipes.db", "configblender-latest.db", "configblender-20261201T100000Z.db.bak", ".configblender-backup-123.tmp"}
	for _, name := range others {
		os.WriteFile(filepath.Join(dir, name), nil, 0o600)
	}
	os.Mkdir(filepath.Join(dir, recipesource.BackupFileName(base.Add(-time.Hour))), 0o700) // a directory with a backup's name

	deleted, err := recipesource.PruneBackups(dir, 2)
	if err != nil {
		t.Fatalf("PruneBackups: %v", err)
	}
	if len(deleted) != 3 {
		t.Errorf("deleted %v, want the 3 oldest backups", deleted)
	}
	assertOnlyFiles(t, dir, append(append([]string{recipesource.BackupFileName(base.Add(-time.Hour))}, others...), backups[3:]...)...)

	if _, err := recipesource.PruneBackups(dir, 0); err == nil {
		t.Error("PruneBackups(keep=0): want an error")
	}
}

func TestBackupFileName(t *testing.T) {
	got := recipesource.BackupFileName(time.Date(2026, 12, 4, 15, 30, 5, 0, time.FixedZone("CET", 3600)))
	if want := "configblender-20261204T143005Z.db"; got != want {
		t.Errorf("BackupFileName = %q, want %q (UTC)", got, want)
	}
}

func TestCheckBackupDir(t *testing.T) {
	if err := recipesource.CheckBackupDir(t.TempDir()); err != nil {
		t.Errorf("writable dir: %v", err)
	}
	if err := recipesource.CheckBackupDir(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("missing dir: want an error")
	}
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if err := recipesource.CheckBackupDir(file); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a file: err = %v, want 'not a directory'", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	ro := t.TempDir()
	os.Chmod(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	if err := recipesource.CheckBackupDir(ro); err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Errorf("read-only dir: err = %v, want 'not writable'", err)
	}
}

// fixtureStore holds two Recipes (3 versions in all), one Git source with
// credentials, a human and a service account, and the session key.
func fixtureStore(t *testing.T, path string) *recipesource.Store {
	t.Helper()
	ctx := context.Background()
	store := openStore(t, path)
	store.Put(ctx, "app", &recipe.Spec{}, "test")
	store.Put(ctx, "app", &recipe.Spec{}, "test")
	store.Put(ctx, "other", &recipe.Spec{}, "test")
	store.PutSource(ctx, "repo", &gitsourcedb.GitSource{Repo: "https://example.com/r.git", Auth: &gitsourcedb.Credentials{Username: "u", Password: "s3cret-token"}})
	if err := store.CreateUser(ctx, "alice", "alice-password", userdb.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateServiceAccount(ctx, "ci", userdb.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SessionSecret(ctx); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestCheckBackup_GoodBackup(t *testing.T) {
	dir := t.TempDir()
	store := fixtureStore(t, filepath.Join(dir, "recipes.db"))
	path := filepath.Join(dir, "backup.db")
	n := backupTo(t, store, path)

	sum, err := recipesource.CheckBackup(path)
	if err != nil {
		t.Fatalf("CheckBackup: %v", err)
	}
	want := recipesource.BackupSummary{Size: n, Recipes: 2, RecipeVersions: 3, Sources: 1, HumanAccounts: 1, ServiceAccounts: 1, SessionKey: true}
	if *sum != want {
		t.Errorf("summary = %+v, want %+v", *sum, want)
	}
}

func TestCheckBackup_RejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	store := fixtureStore(t, filepath.Join(dir, "recipes.db"))
	var good bytes.Buffer
	if _, err := store.Backup(&good); err != nil {
		t.Fatal(err)
	}

	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := map[string]string{
		"truncated":     write("truncated.db", good.Bytes()[:good.Len()/2]),
		"tiny":          write("tiny.db", good.Bytes()[:100]),
		"empty":         write("empty.db", nil),
		"not bbolt":     write("text.db", bytes.Repeat([]byte("this is not a database\n"), 1000)),
		"missing":       filepath.Join(dir, "missing.db"),
		"directory":     dir,
		"other buckets": otherBoltFile(t, filepath.Join(dir, "foreign.db")),
	}
	for name, path := range cases {
		sum, err := recipesource.CheckBackup(path)
		t.Logf("%s: %v", name, err)
		if err == nil {
			t.Errorf("%s: CheckBackup accepted it: %+v", name, sum)
		}
	}
}

// otherBoltFile writes a valid bbolt file that is not a configblender
// database: one unrelated bucket.
func otherBoltFile(t *testing.T, path string) string {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bbolt.Tx) error {
		_, err := tx.CreateBucket([]byte("something-else"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

// BackupLocal copies a database no server has open, and refuses one a
// process holds open instead of blocking.
func TestBackupLocal(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "recipes.db")
	store := fixtureStore(t, dbPath)

	var buf bytes.Buffer
	if _, err := recipesource.BackupLocal(dbPath, &buf); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Errorf("BackupLocal on an open database: err = %v, want a 'locked' refusal", err)
	}
	store.Close()

	out := filepath.Join(dir, "backup.db")
	if _, err := recipesource.WriteBackupFile(out, false, func(w io.Writer) (int64, error) { return recipesource.BackupLocal(dbPath, w) }); err != nil {
		t.Fatalf("BackupLocal: %v", err)
	}
	sum, err := recipesource.CheckBackup(out)
	if err != nil || sum.Recipes != 2 {
		t.Errorf("CheckBackup of the local backup = %+v, %v, want 2 Recipes", sum, err)
	}
	if _, err := recipesource.BackupLocal(filepath.Join(dir, "missing.db"), &buf); err == nil {
		t.Error("BackupLocal of a missing file: want an error, not a new empty database")
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); err == nil {
		t.Error("BackupLocal created the missing database file")
	}
}
