package userdb

import (
	"path/filepath"
	"testing"

	"go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

func hashCost(t *testing.T, s *Store, username string) int {
	t.Helper()
	u, err := s.get(username)
	if err != nil {
		t.Fatalf("get %s: %v", username, err)
	}
	cost, err := bcrypt.Cost(u.PasswordHash)
	if err != nil {
		t.Fatalf("bcrypt.Cost: %v", err)
	}
	return cost
}

// Without WithBcryptCost a store hashes at bcrypt.DefaultCost; with it, at
// the given cost (Create and SetPassword alike); and a hash made at either
// cost verifies through a store configured with the other — bcrypt keeps
// the cost in the hash, so lowering it for tests never breaks verification.
func TestBcryptCost(t *testing.T) {
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "users.db"), 0o600, nil)
	if err != nil {
		t.Fatalf("opening bbolt db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	def, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cheap, err := NewStore(db, WithBcryptCost(bcrypt.MinCost))
	if err != nil {
		t.Fatalf("NewStore(WithBcryptCost): %v", err)
	}

	if err := def.Create("slow", "pw-slow", RoleRead); err != nil {
		t.Fatalf("Create slow: %v", err)
	}
	if err := cheap.Create("fast", "pw-fast", RoleRead); err != nil {
		t.Fatalf("Create fast: %v", err)
	}
	if got := hashCost(t, def, "slow"); got != bcrypt.DefaultCost {
		t.Errorf("default store hashed at cost %d, want %d", got, bcrypt.DefaultCost)
	}
	if got := hashCost(t, def, "fast"); got != bcrypt.MinCost {
		t.Errorf("WithBcryptCost(MinCost) store hashed at cost %d, want %d", got, bcrypt.MinCost)
	}

	if _, err := cheap.Verify("slow", "pw-slow"); err != nil {
		t.Errorf("DefaultCost hash via MinCost store: %v", err)
	}
	if _, err := def.Verify("fast", "pw-fast"); err != nil {
		t.Errorf("MinCost hash via default store: %v", err)
	}

	if err := cheap.SetPassword("slow", "pw-slow-2"); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	if got := hashCost(t, def, "slow"); got != bcrypt.MinCost {
		t.Errorf("SetPassword on MinCost store hashed at cost %d, want %d", got, bcrypt.MinCost)
	}
}

// An out-of-range cost is ignored rather than passed to bcrypt (which would
// otherwise reject it or silently substitute DefaultCost).
func TestWithBcryptCost_OutOfRangeKeepsDefault(t *testing.T) {
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "users.db"), 0o600, nil)
	if err != nil {
		t.Fatalf("opening bbolt db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	for _, cost := range []int{0, bcrypt.MinCost - 1, bcrypt.MaxCost + 1} {
		s, err := NewStore(db, WithBcryptCost(cost))
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if s.bcryptCost != bcrypt.DefaultCost {
			t.Errorf("WithBcryptCost(%d): cost %d, want %d", cost, s.bcryptCost, bcrypt.DefaultCost)
		}
	}
}
