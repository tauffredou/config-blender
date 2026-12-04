package cli_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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

	store, err := recipesource.Open(filepath.Join(t.TempDir(), "recipes.db"))
	if err != nil {
		t.Fatalf("recipesource.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	keys = map[userdb.Role]string{}
	for _, role := range []userdb.Role{userdb.RoleSourceManager, userdb.RoleRead} {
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
	sources, err := cli.ListSources("", centralURL)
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
	if err := cli.PutSource("", url, src); err != nil {
		t.Fatalf("PutSource: %v", err)
	}
	if got, want := (*authHeaders)[len(*authHeaders)-1], "Bearer "+key; got != want {
		t.Errorf("Authorization header on source put = %q, want %q", got, want)
	}
	if names := sourceNames(t, url); len(names) != 1 || names[0] != "repo" {
		t.Errorf("sources after put = %v, want [repo]", names)
	}

	if err := cli.DeleteSource("", url, "repo"); err != nil {
		t.Fatalf("DeleteSource: %v", err)
	}
	if names := sourceNames(t, url); len(names) != 0 {
		t.Errorf("sources after delete = %v, want none", names)
	}

	// `source test` is authenticated too: with the key it gets past the
	// gate and fails on the unreachable repo, not on a 401/403.
	err := cli.TestSourceConnection("", url, filepath.Join(t.TempDir(), "no-such-repo"), nil)
	if err == nil || strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403") {
		t.Errorf("TestSourceConnection error = %v, want a repo failure past the auth gate", err)
	}
}

func TestRemoteSourceWrite_ReadRoleForbidden(t *testing.T) {
	url, keys, _ := newAuthTestServer(t)
	t.Setenv(cli.APIKeyEnv, keys[userdb.RoleRead])

	err := cli.PutSource("", url, &gitsourcedb.GitSource{Name: "repo", Repo: "https://example.com/repo.git"})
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

	err := cli.PutSource("", url, &gitsourcedb.GitSource{Name: "repo", Repo: "https://example.com/repo.git"})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("PutSource without a key: err = %v, want a 401", err)
	}
	if got := (*authHeaders)[len(*authHeaders)-1]; got != "" {
		t.Errorf("Authorization header without a key = %q, want none", got)
	}
}
