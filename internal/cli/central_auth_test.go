package cli_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"configblender/internal/centralserver"
	"configblender/internal/cli"
	"configblender/internal/gitsourcedb"
	"configblender/internal/recipesource"
	"configblender/internal/userdb"
)

// newAuthTestServer runs a real central service over a scratch Recipe DB
// holding one service account per role under test, and records the
// Authorization header of every request it receives.
func newAuthTestServer(t *testing.T) (url string, keys map[userdb.Role]string, authHeaders *[]string) {
	t.Helper()

	store, err := recipesource.Open(filepath.Join(t.TempDir(), "recipes.db"), recipesource.WithPasswordHashCost(bcrypt.MinCost))
	if err != nil {
		t.Fatalf("recipesource.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	keys = map[userdb.Role]string{}
	for _, role := range []userdb.Role{userdb.RoleAdmin, userdb.RoleSourceManager, userdb.RoleRead} {
		key, err := store.CreateServiceAccount(context.Background(), "svc-"+string(role), role)
		if err != nil {
			t.Fatalf("CreateServiceAccount(%s): %v", role, err)
		}
		keys[role] = key
	}

	var seen []string
	handler := centralserver.New(store).Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, keys, &seen
}

func sourceNames(t *testing.T, centralURL string) []string {
	t.Helper()
	sources, err := cli.ListSources(cli.Target{CentralURL: centralURL})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	names := make([]string, len(sources))
	for i, s := range sources {
		names[i] = s.Name
	}
	return names
}

// A remote source write carries the API key from CONFIGBLENDER_API_KEY as
// a bearer token, and the central service accepts it for a
// source-manager account.
func TestRemoteSourceWrite_SendsAPIKeyAsBearer(t *testing.T) {
	url, keys, authHeaders := newAuthTestServer(t)
	key := keys[userdb.RoleSourceManager]
	t.Setenv(cli.APIKeyEnv, key)

	src := &gitsourcedb.GitSource{Name: "repo", Repo: "https://example.com/repo.git"}
	if err := cli.PutSource(cli.Target{CentralURL: url}, src); err != nil {
		t.Fatalf("PutSource: %v", err)
	}
	if got, want := (*authHeaders)[len(*authHeaders)-1], "Bearer "+key; got != want {
		t.Errorf("Authorization header on source put = %q, want %q", got, want)
	}
	if names := sourceNames(t, url); len(names) != 1 || names[0] != "repo" {
		t.Errorf("sources after put = %v, want [repo]", names)
	}

	if err := cli.DeleteSource(cli.Target{CentralURL: url}, "repo"); err != nil {
		t.Fatalf("DeleteSource: %v", err)
	}
	if names := sourceNames(t, url); len(names) != 0 {
		t.Errorf("sources after delete = %v, want none", names)
	}

	// `source test` is authenticated too: with the key it gets past the
	// gate and fails on the unreachable repo, not on a 401/403.
	err := cli.TestSourceConnection(cli.Target{CentralURL: url}, filepath.Join(t.TempDir(), "no-such-repo"), nil)
	if err == nil || strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403") {
		t.Errorf("TestSourceConnection error = %v, want a repo failure past the auth gate", err)
	}
}

func TestRemoteSourceWrite_ReadRoleForbidden(t *testing.T) {
	url, keys, _ := newAuthTestServer(t)
	t.Setenv(cli.APIKeyEnv, keys[userdb.RoleRead])

	err := cli.PutSource(cli.Target{CentralURL: url}, &gitsourcedb.GitSource{Name: "repo", Repo: "https://example.com/repo.git"})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("PutSource with a read key: err = %v, want a 403", err)
	}
	if names := sourceNames(t, url); len(names) != 0 {
		t.Errorf("sources after a refused put = %v, want none", names)
	}
}

func TestRemoteSourceWrite_NoAPIKeyUnauthorized(t *testing.T) {
	url, _, authHeaders := newAuthTestServer(t)
	t.Setenv(cli.APIKeyEnv, "")

	err := cli.PutSource(cli.Target{CentralURL: url}, &gitsourcedb.GitSource{Name: "repo", Repo: "https://example.com/repo.git"})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("PutSource without a key: err = %v, want a 401", err)
	}
	if got := (*authHeaders)[len(*authHeaders)-1]; got != "" {
		t.Errorf("Authorization header without a key = %q, want none", got)
	}
}

// A remote read without a key, or with a refused one, ends with an error
// telling the user to set CONFIGBLENDER_API_KEY to a service account's key —
// not a bare "401".
func TestRemoteRead_Unauthenticated_ErrorNamesAPIKeyEnv(t *testing.T) {
	url, keys, _ := newAuthTestServer(t)
	target := cli.Target{CentralURL: url}

	for name, key := range map[string]string{"no key": "", "bad key": "cbk_not-a-real-key"} {
		t.Setenv(cli.APIKeyEnv, key)
		reads := map[string]func() error{
			"list":    func() error { _, err := cli.ListRecipeNames(target); return err },
			"get":     func() error { _, err := cli.GetRecipeSpec(target, "app", 0); return err },
			"history": func() error { _, err := cli.ListRecipeVersions(target, "app"); return err },
			"resolve": func() error { _, err := cli.ResolveRecipe(target, "app"); return err },
			"source":  func() error { _, err := cli.ListSources(target); return err },
		}
		for read, fn := range reads {
			err := fn()
			if err == nil {
				t.Errorf("%s (%s): want an error", read, name)
				continue
			}
			msg := err.Error()
			if !strings.Contains(msg, "set "+cli.APIKeyEnv) || !strings.Contains(msg, "service account") {
				t.Errorf("%s (%s): error = %q, want it to tell the user to set %s to a service account's key", read, name, msg, cli.APIKeyEnv)
			}
		}
	}

	// With a valid key of the weakest role, the same reads go through.
	t.Setenv(cli.APIKeyEnv, keys[userdb.RoleRead])
	if _, err := cli.ListRecipeNames(target); err != nil {
		t.Errorf("list with a read key: %v", err)
	}
}

func TestTarget_CentralCAWithoutCentralURL(t *testing.T) {
	_, err := cli.ListRecipeNames(cli.Target{DB: filepath.Join(t.TempDir(), "r.db"), CentralCA: "ca.pem"})
	if err == nil || !strings.Contains(err.Error(), "--central-ca") {
		t.Fatalf("err = %v, want a --central-ca usage error", err)
	}
}
