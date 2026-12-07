package cli

import (
	"errors"
	"os/user"
	"testing"
)

func TestLocalAuthor(t *testing.T) {
	orig := currentOSUser
	t.Cleanup(func() { currentOSUser = orig })

	for _, tc := range []struct {
		name string
		fn   func() (*user.User, error)
		want string
	}{
		{"os user", func() (*user.User, error) { return &user.User{Username: "malo"}, nil }, "local:malo"},
		{"lookup error", func() (*user.User, error) { return nil, errors.New("no passwd entry") }, "local:unknown"},
		{"empty username", func() (*user.User, error) { return &user.User{}, nil }, "local:unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			currentOSUser = tc.fn
			if got := LocalAuthor(); got != tc.want {
				t.Errorf("LocalAuthor() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDisplayAuthor(t *testing.T) {
	if got := DisplayAuthor(""); got != "—" {
		t.Errorf(`DisplayAuthor("") = %q, want "—"`, got)
	}
	if got := DisplayAuthor("alice"); got != "alice" {
		t.Errorf(`DisplayAuthor("alice") = %q, want "alice"`, got)
	}
}
