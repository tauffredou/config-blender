package cli

import (
	"context"
	"fmt"
	"io"

	"configblender/internal/recipesource"
)

// Backup writes a consistent copy of the database t names to out (mode
// 0600) and returns its size: from the central service (admin service
// account key in APIKeyEnv), or from a local database no server has open.
// out is written through a temporary file renamed at the end, so a failed
// or interrupted download never leaves a partial file named out; an
// existing out is refused unless force is set.
func Backup(t Target, out string, force bool) (int64, error) {
	if err := t.validate(); err != nil {
		return 0, err
	}
	if out == "" {
		return 0, fmt.Errorf("-o <file> is required")
	}

	if t.DB != "" {
		return recipesource.WriteBackupFile(out, force, func(w io.Writer) (int64, error) {
			return recipesource.BackupLocal(t.DB, w)
		})
	}

	client, err := newCentralClient(t)
	if err != nil {
		return 0, err
	}
	n, err := recipesource.WriteBackupFile(out, force, func(w io.Writer) (int64, error) {
		return client.Backup(context.Background(), w)
	})
	return n, explainAuth(err)
}

// CheckBackup verifies that the file at path is a complete configblender
// database and summarizes what it holds — counts only, never a secret.
// Run it before putting a backup in place of the server's --recipe-db.
func CheckBackup(path string) (*recipesource.BackupSummary, error) {
	return recipesource.CheckBackup(path)
}
