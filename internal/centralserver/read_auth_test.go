package centralserver_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"configblender/internal/centralapi"
	"configblender/internal/centralserver"
	"configblender/internal/recipesource"
	"configblender/recipe"
)

// readEndpoints is every /v1 GET that serves configuration data — each must
// refuse a caller without an identity and accept any role (authz.ActionRead).
// newReadFixture stores the "app" Recipe twice so every one of these answers
// 200 for an authenticated caller.
var readEndpoints = []string{
	centralapi.ResolvePath + "?recipe=app",
	centralapi.RecipesPath,
	centralapi.RecipesPath + "/app",
	centralapi.RecipesPath + "/app/versions",
	centralapi.RecipesPath + "/app/versions/1",
	centralapi.SourcesPath,
}

// newReadFixture is newTestServer plus a two-version, layer-less Recipe
// named "app", written through the API as the bootstrap admin.
func newReadFixture(t *testing.T) *httptest.Server {
	t.Helper()
	srv := newTestServer(t)
	admin := adminSession(t, srv)
	for range 2 {
		body, _ := json.Marshal(recipe.Spec{Name: "app"})
		req, _ := http.NewRequest(http.MethodPut, srv.URL+centralapi.RecipesPath+"/app", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatalf("PUT recipe: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("PUT recipe: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
		}
	}
	return srv
}

func get(t *testing.T, client *http.Client, url string, header http.Header) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// Without an identity, every read endpoint answers 401 with the same body
// as an unauthenticated write — no data, no hint of what exists.
func TestReadEndpoints_NoIdentity_Return401(t *testing.T) {
	srv := newReadFixture(t)

	// The body an unauthenticated write gets, for comparison.
	req, _ := http.NewRequest(http.MethodPut, srv.URL+centralapi.RecipesPath+"/app", strings.NewReader("{}"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT: %v", err)
	}
	writeBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	for _, path := range readEndpoints {
		for name, header := range map[string]http.Header{
			"no credentials":        nil,
			"unknown API key":       {"Authorization": {"Bearer cbk_not-a-real-key"}},
			"forged session cookie": {"Cookie": {"cb_session=admin|9999999999.forged"}},
		} {
			status, body := get(t, http.DefaultClient, srv.URL+path, header)
			if status != http.StatusUnauthorized {
				t.Errorf("GET %s (%s): status = %d, want %d", path, name, status, http.StatusUnauthorized)
			}
			if body != string(writeBody) {
				t.Errorf("GET %s (%s): body = %q, want the unauthenticated-write body %q", path, name, body, writeBody)
			}
		}
	}
}

// Reading needs an identity, not a privilege: a service-account key of each
// of the four roles, and a human session, may read everything.
func TestReadEndpoints_AnyRole_Accepted(t *testing.T) {
	srv := newReadFixture(t)

	for _, role := range []string{"admin", "source-manager", "contributor", "read"} {
		key := createServiceAccount(t, srv, "svc-"+role, role)
		for _, path := range readEndpoints {
			status, body := get(t, http.DefaultClient, srv.URL+path, http.Header{"Authorization": {"Bearer " + key}})
			if status != http.StatusOK {
				t.Errorf("GET %s with a %s key: status = %d (%s), want %d", path, role, status, body, http.StatusOK)
			}
		}
	}

	session := clientWithCookies(t, srv)
	loginAsUser(t, srv, session, "reader", "reader-password", "read")
	for _, path := range readEndpoints {
		if status, body := get(t, session, srv.URL+path, nil); status != http.StatusOK {
			t.Errorf("GET %s with a read-role session: status = %d (%s), want %d", path, status, body, http.StatusOK)
		}
	}
}

// What stays open: the probes, the login/logout/session endpoints (how an
// identity is obtained) and the embedded webui's static files.
func TestOpenEndpoints_NoIdentityNeeded(t *testing.T) {
	srv := newTestServer(t)

	for _, path := range []string{"/healthz", "/readyz", "/metrics", centralapi.SessionPath, "/", "/index.html"} {
		if status, body := get(t, http.DefaultClient, srv.URL+path, nil); status != http.StatusOK {
			t.Errorf("GET %s without identity: status = %d (%s), want %d", path, status, body, http.StatusOK)
		}
	}

	resp, err := http.Post(srv.URL+centralapi.LogoutPath, "application/json", nil)
	if err != nil {
		t.Fatalf("POST logout: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("POST logout without identity: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}

	body, _ := json.Marshal(centralapi.LoginRequest{Username: testAdminUser, Password: testAdminPassword})
	resp, err = http.Post(srv.URL+centralapi.LoginPath, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST login: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("POST login without identity: status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

// The session cookie is Secure when the server is reached over HTTPS, and
// not over plain HTTP — where a Secure cookie would never be sent back,
// breaking local dev login.
func TestLogin_SessionCookieSecureOnlyOverHTTPS(t *testing.T) {
	store, err := recipesource.Open(t.TempDir()+"/recipes.db", recipesource.WithPasswordHashCost(bcrypt.MinCost))
	if err != nil {
		t.Fatalf("recipesource.Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.CreateUser(t.Context(), testAdminUser, testAdminPassword, "admin"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	handler := centralserver.New(store).Handler()

	for _, tc := range []struct {
		name       string
		srv        *httptest.Server
		wantSecure bool
	}{
		{"https", httptest.NewTLSServer(handler), true},
		{"http", httptest.NewServer(handler), false},
	} {
		t.Cleanup(tc.srv.Close)
		body, _ := json.Marshal(centralapi.LoginRequest{Username: testAdminUser, Password: testAdminPassword})
		resp, err := tc.srv.Client().Post(tc.srv.URL+centralapi.LoginPath, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("%s: POST login: %v", tc.name, err)
		}
		resp.Body.Close()
		cookies := resp.Cookies()
		if len(cookies) != 1 {
			t.Fatalf("%s: login set %d cookies, want 1", tc.name, len(cookies))
		}
		if cookies[0].Secure != tc.wantSecure {
			t.Errorf("%s: session cookie Secure = %v, want %v", tc.name, cookies[0].Secure, tc.wantSecure)
		}
	}
}
