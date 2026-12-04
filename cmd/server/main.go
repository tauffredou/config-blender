// Command server runs configblender's central service
// (docs/04-kubernetes.md §4.2): it owns the Recipe database, the Git
// fetch, and the Starlark resolution, exposed over HTTP to per-cluster
// controllers (cmd/manager) — the "Vault" side of the ESO+Vault-shaped
// split.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"configblender/internal/centralserver"
	"configblender/internal/recipesource"
	"configblender/internal/userdb"
)

func main() {
	dbPath := flag.String("recipe-db", "/data/recipes.db", "path to the Recipe database — also holds the Git source registry (docs/05-recipe-and-crd.md §5.2)")
	addr := flag.String("addr", ":8080", "address to listen on")
	tlsCert := flag.String("tls-cert", "", "PEM certificate (chain) to serve HTTPS with — requires --tls-key; without both, plain HTTP")
	tlsKey := flag.String("tls-key", "", "PEM private key matching --tls-cert")
	backupDir := flag.String("backup-dir", "", "enables automatic backups of the Recipe database into this existing, writable directory (files configblender-<UTC timestamp>.db, mode 0600); they hold the Git credentials in clear and the session-signing key — protect the directory like the database. Disabled when empty")
	backupInterval := flag.Duration("backup-interval", 24*time.Hour, "time between two automatic backups, minimum 1m; the first one is taken one interval after startup, not at startup (with --backup-dir)")
	backupKeep := flag.Int("backup-keep", 7, "number of automatic backups to keep in --backup-dir, minimum 1; older ones are deleted after each successful backup, other files in the directory are never touched")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(log)

	useTLS, err := tlsEnabled(*tlsCert, *tlsKey)
	if err != nil {
		log.Error("invalid TLS flags", "error", err)
		os.Exit(1)
	}

	backups, err := backupSchedule(*backupDir, *backupInterval, *backupKeep)
	if err != nil {
		log.Error("invalid backup flags", "error", err)
		os.Exit(1)
	}

	store, err := openStore(*dbPath, log)
	if err != nil {
		log.Error("unable to open recipe database", "path", *dbPath, "error", err)
		os.Exit(1)
	}
	defer store.Close()

	if err := bootstrapAdmin(store, log); err != nil {
		log.Error("unable to bootstrap the initial admin user", "error", err)
		os.Exit(1)
	}

	opts := []centralserver.Option{centralserver.WithLogger(log)}
	if backups != nil {
		opts = append(opts, centralserver.WithScheduledBackups(*backups))
	}
	central := centralserver.New(store, opts...)
	if backups != nil {
		log.Info("automatic backups enabled", "dir", backups.Dir, "interval", backups.Interval.String(), "keep", backups.Keep, "first_backup_at", time.Now().Add(backups.Interval).UTC().Format(time.RFC3339))
		go central.RunScheduledBackups(context.Background())
	}

	srv := newHTTPServer(*addr, central.Handler())
	if useTLS {
		log.Info("configblender central service listening (HTTPS)", "addr", *addr, "recipe-db", *dbPath)
		err = srv.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		log.Warn("serving plain HTTP: traffic, API keys and session cookies are unencrypted — set --tls-cert and --tls-key to serve HTTPS")
		log.Info("configblender central service listening (HTTP)", "addr", *addr, "recipe-db", *dbPath)
		err = srv.ListenAndServe()
	}
	if err != nil {
		log.Error("server exited with an error", "error", err)
		os.Exit(1)
	}
}

// openStore opens the Recipe database the way the central service runs
// it. Kept out of main so TestProductionPasswordHashCost exercises this
// exact call: it must never pass recipesource.WithPasswordHashCost, which
// exists only for tests — production hashes passwords at
// bcrypt.DefaultCost.
func openStore(dbPath string, log *slog.Logger) (*recipesource.Store, error) {
	return recipesource.Open(dbPath, recipesource.WithLogger(log))
}

// minBackupInterval is the shortest --backup-interval accepted: each
// backup is a full copy of the database, more often than this is a
// misconfiguration.
const minBackupInterval = time.Minute

// backupSchedule validates the --backup-* flags: nil (automatic backups
// disabled) without --backup-dir; otherwise an error unless the interval
// and keep count are in range and the directory exists and is writable —
// checked here, at startup, so a misconfiguration stops the server instead
// of failing every scheduled backup.
func backupSchedule(dir string, interval time.Duration, keep int) (*centralserver.BackupSchedule, error) {
	if dir == "" {
		return nil, nil
	}
	if interval < minBackupInterval {
		return nil, fmt.Errorf("--backup-interval %s is below the minimum of %s", interval, minBackupInterval)
	}
	if keep < 1 {
		return nil, fmt.Errorf("--backup-keep %d is below the minimum of 1", keep)
	}
	if err := recipesource.CheckBackupDir(dir); err != nil {
		return nil, fmt.Errorf("--backup-dir: %w", err)
	}
	return &centralserver.BackupSchedule{Dir: dir, Interval: interval, Keep: keep}, nil
}

// tlsEnabled validates --tls-cert/--tls-key: both set serves HTTPS,
// neither serves plain HTTP (local dev), one without the other is a
// configuration mistake that must not silently fall back to plain HTTP.
func tlsEnabled(certFile, keyFile string) (bool, error) {
	switch {
	case certFile != "" && keyFile != "":
		return true, nil
	case certFile == "" && keyFile == "":
		return false, nil
	case certFile == "":
		return false, errors.New("--tls-key is set without --tls-cert: set both to serve HTTPS, or neither for plain HTTP")
	default:
		return false, errors.New("--tls-cert is set without --tls-key: set both to serve HTTPS, or neither for plain HTTP")
	}
}

// newHTTPServer builds the central service's http.Server: TLS 1.2 minimum
// when served with ListenAndServeTLS (ignored on plain HTTP), and a header
// read timeout so a slow client cannot hold a connection open forever.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
	}
}

// adminUserStore is what bootstrapAdmin needs from the Recipe store —
// satisfied by *recipesource.Store.
type adminUserStore interface {
	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, username, password string, role userdb.Role) error
}

// bootstrapAdmin creates the first admin account when the user store is
// empty — otherwise there would be no way to reach the (admin-only)
// POST /v1/users endpoint at all on a brand-new deployment. Username
// defaults to "admin"; the password comes from CONFIGBLENDER_ADMIN_PASSWORD,
// or is generated and logged once if that's unset. A no-op once at least
// one user exists, so it never overwrites an operator's own accounts on a
// later restart.
func bootstrapAdmin(store adminUserStore, log *slog.Logger) error {
	ctx := context.Background()
	count, err := store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	username := os.Getenv("CONFIGBLENDER_ADMIN_USER")
	if username == "" {
		username = "admin"
	}
	password := os.Getenv("CONFIGBLENDER_ADMIN_PASSWORD")
	generated := password == ""
	if generated {
		password, err = userdb.RandomPassword()
		if err != nil {
			return err
		}
	}

	if err := store.CreateUser(ctx, username, password, userdb.RoleAdmin); err != nil {
		return err
	}
	if generated {
		log.Warn("no users existed — created an initial admin account with a generated password; log in once and change it, or set CONFIGBLENDER_ADMIN_PASSWORD to control it explicitly next time", "username", username, "password", password)
	} else {
		log.Info("no users existed — created an initial admin account from CONFIGBLENDER_ADMIN_USER/CONFIGBLENDER_ADMIN_PASSWORD", "username", username)
	}
	return nil
}
