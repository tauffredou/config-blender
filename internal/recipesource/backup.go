package recipesource

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"go.etcd.io/bbolt"

	"configblender/internal/userdb"
)

// Backup and restore of the one bbolt file every store shares
// (docs/05-recipe-and-crd.md §5.2, "Backup and restore"). A backup is a
// byte-for-byte bbolt file: restoring one is stopping the server, putting
// the file in place of --recipe-db and starting it again — there is no
// restore code path. It holds everything the database holds, Git
// credentials in clear and the session-signing key included, so it is as
// sensitive as the database itself: every file written here is 0600.

// Backup writes a consistent copy of the whole database to w and returns
// the number of bytes written. The copy is taken from one read
// transaction, so it is the state of a single point in time while the
// server keeps serving reads and writes (bbolt readers never block
// writers).
func (s *Store) Backup(w io.Writer) (int64, error) {
	return s.BackupSized(func(int64) io.Writer { return w })
}

// BackupSized is Backup for a caller that must know the copy's exact size
// before the first byte, e.g. to send it as an HTTP Content-Length: begin
// is called once, inside the read transaction, with that size, and returns
// the writer to copy into.
func (s *Store) BackupSized(begin func(size int64) io.Writer) (int64, error) {
	return backupDB(s.rawDB, begin)
}

func backupDB(db *bbolt.DB, begin func(size int64) io.Writer) (int64, error) {
	var n int64
	err := db.View(func(tx *bbolt.Tx) error {
		var err error
		n, err = tx.WriteTo(begin(tx.Size()))
		return err
	})
	if err != nil {
		return n, fmt.Errorf("recipesource: backing up the database: %w", err)
	}
	return n, nil
}

// BackupLocal writes a consistent copy of the database file at dbPath to w,
// for a database no server has open (the CLI's `backup --db`). The file is
// opened read-only; if a running server holds it, this fails after a
// short wait instead of blocking — back that one up over the API.
func BackupLocal(dbPath string, w io.Writer) (int64, error) {
	db, err := openReadOnly(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return backupDB(db, func(int64) io.Writer { return w })
}

func openReadOnly(path string) (*bbolt.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("recipesource: %w", err)
	}
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{ReadOnly: true, Timeout: time.Second})
	if errors.Is(err, bbolt.ErrTimeout) {
		return nil, fmt.Errorf("recipesource: %s is locked by another process (a running server?): stop it, or back it up through the server's API", path)
	}
	if err != nil {
		return nil, fmt.Errorf("recipesource: opening %s: %w", path, err)
	}
	return db, nil
}

// backupNamePattern matches the names BackupFileName produces — the only
// files PruneBackups ever deletes.
var backupNamePattern = regexp.MustCompile(`^configblender-\d{8}T\d{6}Z\.db$`)

// BackupFileName returns the file name a backup taken at t gets:
// configblender-<UTC timestamp>.db, e.g. configblender-20261204T153000Z.db.
// Names sort lexically in time order.
func BackupFileName(t time.Time) string {
	return "configblender-" + t.UTC().Format("20060102T150405Z") + ".db"
}

// WriteBackupFile writes a backup to path with mode 0600: write is called
// with a temporary file in the same directory, which is synced and only
// then moved to path, so an interrupted or failed backup never leaves a
// partial file under path. If path exists, WriteBackupFile fails unless
// overwrite is set; without overwrite the final step is a hard link, which
// fails rather than replace a file created meanwhile (a re-checked rename
// where the filesystem has no hard links).
func WriteBackupFile(path string, overwrite bool, write func(io.Writer) (int64, error)) (int64, error) {
	if !overwrite {
		if _, err := os.Lstat(path); err == nil {
			return 0, fmt.Errorf("%s already exists (use --force to overwrite it)", path)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".configblender-backup-*.tmp")
	if err != nil {
		return 0, fmt.Errorf("creating a temporary file next to %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op once linked/renamed away

	n, err := func() (int64, error) {
		defer tmp.Close()
		if err := tmp.Chmod(0o600); err != nil {
			return 0, err
		}
		n, err := write(tmp)
		if err != nil {
			return n, err
		}
		if err := tmp.Sync(); err != nil {
			return n, err
		}
		return n, tmp.Close()
	}()
	if err != nil {
		return n, err
	}

	if overwrite {
		err = os.Rename(tmpPath, path)
	} else {
		err = os.Link(tmpPath, path)
		if err != nil && !errors.Is(err, os.ErrExist) {
			// A filesystem without hard links (some network volumes):
			// fall back to a rename after checking again, which leaves
			// only a narrow race with a file created in between.
			if _, statErr := os.Lstat(path); statErr == nil {
				err = os.ErrExist
			} else {
				err = os.Rename(tmpPath, path)
			}
		}
	}
	if errors.Is(err, os.ErrExist) {
		return n, fmt.Errorf("%s already exists (use --force to overwrite it)", path)
	}
	if err != nil {
		return n, fmt.Errorf("moving the backup to %s: %w", path, err)
	}
	return n, nil
}

// PruneBackups deletes the oldest backups in dir — files whose name matches
// BackupFileName's pattern, and nothing else — so that only the newest keep
// remain. It returns the paths it deleted.
func PruneBackups(dir string, keep int) ([]string, error) {
	if keep < 1 {
		return nil, fmt.Errorf("keep must be at least 1, got %d", keep)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && backupNamePattern.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return nil, nil
	}
	sort.Strings(names)
	var deleted []string
	for _, name := range names[:len(names)-keep] {
		p := filepath.Join(dir, name)
		if err := os.Remove(p); err != nil {
			return deleted, err
		}
		deleted = append(deleted, p)
	}
	return deleted, nil
}

// CheckBackupDir verifies that dir exists, is a directory and that a file
// can be created in it — what the central service checks at startup before
// it accepts --backup-dir, so a misconfiguration fails the start instead of
// every scheduled backup.
func CheckBackupDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("backup directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("backup directory %s is not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".configblender-write-check-*")
	if err != nil {
		return fmt.Errorf("backup directory %s is not writable: %w", dir, err)
	}
	f.Close()
	return os.Remove(f.Name())
}

// BackupSummary is what CheckBackup found in a backup file — counts only,
// never a credential, hash or key.
type BackupSummary struct {
	Size            int64
	Recipes         int
	RecipeVersions  int
	Sources         int
	HumanAccounts   int
	ServiceAccounts int
	// SessionKey reports whether the session-signing key is present (it
	// is once a central service has run on the database): restoring a
	// backup that has it keeps existing browser sessions valid.
	SessionKey bool
}

// expectedBuckets are the top-level buckets every configblender database
// has once Open has run on it — one per store sharing the file.
var expectedBuckets = []string{"recipes", "recipe_versions", "gitsources", "users", "api_keys", "meta"}

// CheckBackup opens the backup at path read-only and verifies that it is a
// complete, internally consistent bbolt file holding every bucket a
// configblender database has, then counts what it holds. Run it on a backup
// before putting it in place of --recipe-db.
func CheckBackup(path string) (*BackupSummary, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}
	db, err := openReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("%s is not a readable bbolt database: %w", path, err)
	}
	defer db.Close()

	sum := &BackupSummary{Size: info.Size()}
	err = db.View(func(tx *bbolt.Tx) error {
		// A truncated copy still has valid meta pages; its high-water mark
		// then points past the end of the file. Check that before walking
		// any page, which would read past the end of the mapping.
		if tx.Size() > info.Size() {
			return fmt.Errorf("truncated: the database spans %d bytes but the file holds %d", tx.Size(), info.Size())
		}
		var missing []string
		for _, name := range expectedBuckets {
			if tx.Bucket([]byte(name)) == nil {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("not a configblender database: missing bucket(s) %v", missing)
		}
		// Drain the whole channel: tx.Check walks pages in a goroutine
		// that must finish before this transaction closes.
		var checkErr error
		for err := range tx.Check() {
			if checkErr == nil {
				checkErr = err
			}
		}
		if checkErr != nil {
			return fmt.Errorf("inconsistent: %w", checkErr)
		}

		sum.Recipes = tx.Bucket([]byte("recipes")).Stats().KeyN
		versions := tx.Bucket([]byte("recipe_versions"))
		if err := versions.ForEachBucket(func(k []byte) error {
			sum.RecipeVersions += versions.Bucket(k).Stats().KeyN
			return nil
		}); err != nil {
			return err
		}
		sum.Sources = tx.Bucket([]byte("gitsources")).Stats().KeyN
		if err := tx.Bucket([]byte("users")).ForEach(func(k, v []byte) error {
			var u userdb.User
			if err := json.Unmarshal(v, &u); err != nil {
				return fmt.Errorf("account %q is unreadable: %w", k, err)
			}
			if u.Kind == userdb.KindService {
				sum.ServiceAccounts++
			} else {
				sum.HumanAccounts++
			}
			return nil
		}); err != nil {
			return err
		}
		sum.SessionKey = tx.Bucket(metaBucket).Get(sessionSecretKey) != nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return sum, nil
}
