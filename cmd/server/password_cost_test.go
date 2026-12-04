package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"

	"configblender/internal/userdb"
)

// TestProductionPasswordHashCost guards the production password-hashing
// cost: tests lower it to bcrypt.MinCost (recipesource.WithPasswordHashCost)
// to stay fast, and nothing but this test stops that option, or a lowered
// default, from reaching the real server. It goes through the server's own
// construction path (openStore → bootstrapAdmin, then a password change),
// then reads the stored hashes straight from the bbolt file and checks the
// cost bcrypt recorded in each.
func TestProductionPasswordHashCost(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recipes.db")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Setenv("CONFIGBLENDER_ADMIN_USER", "admin")
	t.Setenv("CONFIGBLENDER_ADMIN_PASSWORD", "initial-password")

	store, err := openStore(dbPath, log)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	if err := bootstrapAdmin(store, log); err != nil {
		store.Close()
		t.Fatalf("bootstrapAdmin: %v", err)
	}
	if err := store.CreateUser(t.Context(), "alice", "alice-password", userdb.RoleRead); err != nil {
		store.Close()
		t.Fatalf("CreateUser: %v", err)
	}
	if err := store.SetUserPassword(t.Context(), "alice", "alice-password-2"); err != nil {
		store.Close()
		t.Fatalf("SetUserPassword: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	db, err := bbolt.Open(dbPath, 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("reopening %s: %v", dbPath, err)
	}
	defer db.Close()
	for _, username := range []string{"admin", "alice"} {
		var u userdb.User
		err := db.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte("users"))
			if b == nil {
				t.Fatal(`no "users" bucket in the Recipe database`)
			}
			raw := b.Get([]byte(username))
			if raw == nil {
				t.Fatalf("user %q not stored", username)
			}
			return json.Unmarshal(raw, &u)
		})
		if err != nil {
			t.Fatalf("reading user %q: %v", username, err)
		}
		cost, err := bcrypt.Cost(u.PasswordHash)
		if err != nil {
			t.Fatalf("user %q: bcrypt.Cost: %v", username, err)
		}
		if cost < bcrypt.DefaultCost {
			t.Errorf("user %q: production hashed its password at bcrypt cost %d, want at least bcrypt.DefaultCost (%d)", username, cost, bcrypt.DefaultCost)
		}
	}
}
